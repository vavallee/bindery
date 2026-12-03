package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// Every bound a descriptor displays is enforced on write. The table is the
// registry itself, so a new bounded key is covered without a new case.
func TestValidateSettingValue_EnforcesDescriptorBounds(t *testing.T) {
	step := func(d SettingDescriptor, bound string, delta int) string {
		if d.Type == SettingTypeInt {
			n, err := strconv.Atoi(bound)
			if err != nil {
				t.Fatalf("%s: bound %q is not an int", d.Key, bound)
			}
			return strconv.Itoa(n + delta)
		}
		dur, err := time.ParseDuration(bound)
		if err != nil {
			t.Fatalf("%s: bound %q is not a duration", d.Key, bound)
		}
		return (dur + time.Duration(delta)*time.Minute).String()
	}
	for _, d := range SettingDescriptors() {
		if d.Type != SettingTypeInt && d.Type != SettingTypeDuration {
			continue
		}
		accept := []string{""}
		var reject []string
		if d.Min != "" {
			accept = append(accept, d.Min)
			reject = append(reject, step(d, d.Min, -1))
		}
		if d.Max != "" {
			accept = append(accept, d.Max)
			reject = append(reject, step(d, d.Max, 1))
		}
		if d.Type == SettingTypeInt {
			reject = append(reject, "soon", "1.5")
		}
		for _, v := range accept {
			if err := validateSettingValue(d.Key, v); err != nil {
				t.Errorf("%s %q refused: %v", d.Key, v, err)
			}
		}
		for _, v := range reject {
			if err := validateSettingValue(d.Key, v); err == nil {
				t.Errorf("%s %q accepted, outside min %q max %q", d.Key, v, d.Min, d.Max)
			}
		}
	}
}

func TestValidateSettingValue_PathsMustBeAbsolute(t *testing.T) {
	// A working directory holding a folder and an executable, so a relative
	// path would pass the stat checks and only the absolute rule refuses it.
	t.Chdir(t.TempDir())
	if err := os.Mkdir("books", 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("calibredb", []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // the validator requires an executable bit
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, value string }{
		{SettingCWAIngestPath, ".."},
		{SettingCWAIngestPath, "books"},
		{SettingImportDropFolder, "books"},
		{SettingImportAudiobookDropFolder, "."},
		{SettingImportSourceFolders, "books"},
		{SettingCalibreLibraryPath, "books"},
		{SettingCalibreBinaryPath, "calibredb"},
	} {
		if err := validateSettingValue(tc.key, tc.value); err == nil {
			t.Errorf("%s %q accepted, want a refusal", tc.key, tc.value)
		}
		if err := validateSettingValue(tc.key, ""); err != nil {
			t.Errorf("%s: empty must still clear: %v", tc.key, err)
		}
	}
	// A folder with no metadata.db is a Calibre library not made yet.
	if err := validateSettingValue(SettingCalibreLibraryPath, t.TempDir()); err != nil {
		t.Errorf("empty library folder refused: %v", err)
	}
}

func TestAbsolutePathWanted_NamesTheDriveLetterOnWindows(t *testing.T) {
	if got := absolutePathWanted("windows"); !strings.Contains(got, `C:\books`) || !strings.Contains(got, `\\server\books`) {
		t.Errorf("windows wording %q gives no drive letter or UNC example", got)
	}
	if got := absolutePathWanted("linux"); got != "an absolute path" {
		t.Errorf("linux wording = %q", got)
	}
}

func TestRootFolderCreate_RefusesRelativePath(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	h := NewRootFolderHandler(db.NewRootFolderRepo(database))
	rec := httptest.NewRecorder()
	h.Create(rec, httptest.NewRequest(http.MethodPost, "/rootfolder", bytes.NewBufferString(`{"path":"."}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}
