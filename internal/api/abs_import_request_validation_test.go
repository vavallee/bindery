package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/abs"
	"github.com/vavallee/bindery/internal/models"
)

// --- ABS import --------------------------------------------------------------

type covSyABSImporter struct {
	runsErr     error
	runs        []models.ABSImportRun
	rollbackErr error
	gotRunIDs   []int64
}

func (s *covSyABSImporter) Start(context.Context, abs.ImportConfig) error { return nil }
func (s *covSyABSImporter) Progress() abs.ImportProgress                  { return abs.ImportProgress{} }
func (s *covSyABSImporter) RunsPage(context.Context, int, int) ([]models.ABSImportRun, error) {
	return s.runs, s.runsErr
}
func (s *covSyABSImporter) RollbackPreview(_ context.Context, id int64) (*abs.RollbackResult, error) {
	s.gotRunIDs = append(s.gotRunIDs, id)
	if s.rollbackErr != nil {
		return nil, s.rollbackErr
	}
	return &abs.RollbackResult{RunID: id, Preview: true, Status: "preview"}, nil
}
func (s *covSyABSImporter) Rollback(_ context.Context, id int64) (*abs.RollbackResult, error) {
	s.gotRunIDs = append(s.gotRunIDs, id)
	if s.rollbackErr != nil {
		return nil, s.rollbackErr
	}
	return &abs.RollbackResult{RunID: id, Status: "rolled_back"}, nil
}

func TestABSImportCoverage_StartRejectsMalformedBody(t *testing.T) {
	stub := &stubABSImporter{}
	h := NewABSImportHandler(stub, func(context.Context) ABSStoredConfig { return ABSStoredConfig{} })
	rec := httptest.NewRecorder()
	h.Start(rec, httptest.NewRequest(http.MethodPost, "/api/v1/abs/import", strings.NewReader(`{"dryRun":`)))
	if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != "invalid request body" {
		t.Fatalf("status = %d body=%s, want 400 invalid request body", rec.Code, rec.Body.String())
	}
	if stub.lastCfg.SourceID != "" {
		t.Fatal("importer started despite a malformed body")
	}
}

func TestABSImportCoverage_RunsHydratesAndReportsErrors(t *testing.T) {
	started := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	stub := &covSyABSImporter{runs: []models.ABSImportRun{{ID: 3, SourceID: "default", Status: "completed", StartedAt: started}}}
	h := NewABSImportHandler(stub, func(context.Context) ABSStoredConfig { return ABSStoredConfig{} })

	rec := httptest.NewRecorder()
	h.Runs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/abs/import/runs", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var runs []abs.PersistedImportRun
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].ID != 3 || runs[0].Status != "completed" {
		t.Fatalf("runs = %+v", runs)
	}

	// No runs serialises as [] rather than null.
	stub.runs = nil
	rec = httptest.NewRecorder()
	h.Runs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/abs/import/runs", nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty runs body = %q, want []", rec.Body.String())
	}

	stub.runsErr = errors.New("db down")
	rec = httptest.NewRecorder()
	h.Runs(rec, httptest.NewRequest(http.MethodGet, "/api/v1/abs/import/runs", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestABSImportCoverage_RollbackValidatesRunID(t *testing.T) {
	stub := &covSyABSImporter{}
	h := NewABSImportHandler(stub, func(context.Context) ABSStoredConfig { return ABSStoredConfig{} })
	handlers := map[string]http.HandlerFunc{"preview": h.RollbackPreview, "rollback": h.Rollback}

	for name, fn := range handlers {
		for _, tc := range []struct{ raw, wantErr string }{
			{"", "run id is required"},
			{"  ", "run id is required"},
			{"abc", "invalid run id"},
			{"0", "invalid run id"},
			{"-4", "invalid run id"},
		} {
			rec := httptest.NewRecorder()
			fn(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"runID": tc.raw}))
			if rec.Code != http.StatusBadRequest || covSyErrorBody(t, rec) != tc.wantErr {
				t.Fatalf("%s(%q): status=%d body=%s, want 400 %q", name, tc.raw, rec.Code, rec.Body.String(), tc.wantErr)
			}
		}
	}
	if len(stub.gotRunIDs) != 0 {
		t.Fatalf("importer called with %v for invalid ids", stub.gotRunIDs)
	}

	rec := httptest.NewRecorder()
	h.RollbackPreview(rec, covSyChiReq(http.MethodGet, "/x", "", map[string]string{"runID": "12"}))
	var res abs.RollbackResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.RunID != 12 || !res.Preview {
		t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.Rollback(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"runID": "12"}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "rolled_back") {
		t.Fatalf("rollback status=%d body=%s", rec.Code, rec.Body.String())
	}

	// An error the importer did not classify is a fault underneath it: generic 500.
	stub.rollbackErr = errors.New("run 12: sql: database is locked")
	for name, fn := range handlers {
		rec := httptest.NewRecorder()
		fn(rec, covSyChiReq(http.MethodPost, "/x", "", map[string]string{"runID": "12"}))
		if rec.Code != http.StatusInternalServerError || covSyErrorBody(t, rec) != "internal server error" {
			t.Fatalf("%s: status=%d body=%s, want a generic 500", name, rec.Code, rec.Body.String())
		}
	}
}
