package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/mediaserver"
)

const msSecret = "fixture-token-aaaa"

type fakeTester struct {
	got mediaserver.Server
	err error
}

func (f *fakeTester) test(_ context.Context, s mediaserver.Server) (string, error) {
	f.got = s
	return "Connected to " + s.Name, f.err
}

func newMediaServersHandlerForTest(t *testing.T) (*MediaServersHandler, *db.SettingsRepo, *fakeTester) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	repo := db.NewSettingsRepo(database)
	h := NewMediaServersHandler(mediaserver.NewStore(repo))
	ft := &fakeTester{}
	h.testFn = ft.test
	return h, repo, ft
}

func msDo(t *testing.T, fn http.HandlerFunc, method, body string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/x", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	fn(rec, req)
	return rec, rec.Body.String()
}

func TestMediaServersSaveRedactsToken(t *testing.T) {
	h, _, _ := newMediaServersHandlerForTest(t)
	body := `[{"name":"Jelly","type":"jellyfin","baseUrl":"http://192.168.1.5:8096/","token":"` + msSecret + `","enabled":true}]`
	rec, out := msDo(t, h.Save, "PUT", body)
	if rec.Code != 200 || strings.Contains(out, msSecret) {
		t.Fatalf("code=%d body=%s", rec.Code, out)
	}
	var views []MediaServerView
	_ = json.Unmarshal([]byte(out), &views)
	if len(views) != 1 || !views[0].TokenConfigured || views[0].ID == "" || views[0].BaseURL != "http://192.168.1.5:8096" {
		t.Fatalf("views = %+v", views)
	}
	rec, out = msDo(t, h.List, "GET", "")
	if rec.Code != 200 || strings.Contains(out, msSecret) || !strings.Contains(out, `"tokenConfigured":true`) {
		t.Fatalf("list leaked or lost state: %s", out)
	}
}

func TestMediaServersSaveKeepsTokenWhenBlankAndDropsOnURLMove(t *testing.T) {
	h, _, _ := newMediaServersHandlerForTest(t)
	_, out := msDo(t, h.Save, "PUT", `[{"name":"E","type":"emby","baseUrl":"http://192.168.1.5:8096","token":"`+msSecret+`","enabled":true}]`)
	var v []MediaServerView
	_ = json.Unmarshal([]byte(out), &v)
	id := v[0].ID

	// Blank token, same URL (trailing slash): token kept.
	rec, _ := msDo(t, h.Save, "PUT", `[{"id":"`+id+`","name":"E2","type":"emby","baseUrl":"http://192.168.1.5:8096/","enabled":false}]`)
	if rec.Code != 200 {
		t.Fatalf("code %d", rec.Code)
	}
	if got := h.store.Load(context.Background()); got[0].Token != msSecret || got[0].Name != "E2" || got[0].Enabled {
		t.Fatalf("got %+v", got[0])
	}
	// Blank token, new host: refused, and nothing is written.
	rec, out = msDo(t, h.Save, "PUT", `[{"id":"`+id+`","name":"E2","type":"emby","baseUrl":"http://192.168.1.99:8096","enabled":true}]`)
	if rec.Code != 400 || strings.Contains(out, msSecret) {
		t.Fatalf("code=%d body=%s", rec.Code, out)
	}
	if got := h.store.Load(context.Background()); got[0].BaseURL != "http://192.168.1.5:8096" || got[0].Token != msSecret {
		t.Fatalf("a rejected save changed state: %+v", got[0])
	}
	// New host with a new token: accepted.
	rec, _ = msDo(t, h.Save, "PUT", `[{"id":"`+id+`","name":"E2","type":"emby","baseUrl":"http://192.168.1.99:8096","token":"new","enabled":true}]`)
	if rec.Code != 200 || h.store.Load(context.Background())[0].Token != "new" {
		t.Fatalf("code %d", rec.Code)
	}
}

func TestMediaServersSaveRejectsBadInput(t *testing.T) {
	h, _, _ := newMediaServersHandlerForTest(t)
	for name, body := range map[string]string{
		"metadata url": `[{"name":"n","type":"emby","baseUrl":"http://169.254.169.254","token":"t"}]`,
		"bad type":     `[{"name":"n","type":"kodi","baseUrl":"http://192.168.1.5","token":"t"}]`,
		"no token":     `[{"name":"n","type":"emby","baseUrl":"http://192.168.1.5"}]`,
		"bad json":     `{`,
	} {
		rec, _ := msDo(t, h.Save, "PUT", body)
		if rec.Code != 400 {
			t.Errorf("%s: code %d", name, rec.Code)
		}
	}
	var many []string
	for i := 0; i <= mediaserver.MaxServers; i++ {
		many = append(many, `{"name":"n","type":"emby","baseUrl":"http://192.168.1.5","token":"t"}`)
	}
	if rec, _ := msDo(t, h.Save, "PUT", "["+strings.Join(many, ",")+"]"); rec.Code != 400 {
		t.Errorf("too many: code %d", rec.Code)
	}
	if got := h.store.Load(context.Background()); len(got) != 0 {
		t.Errorf("rejected saves wrote %+v", got)
	}
}

func TestMediaServersTestUsesSavedTokenOnlyForSavedURL(t *testing.T) {
	h, _, ft := newMediaServersHandlerForTest(t)
	_, out := msDo(t, h.Save, "PUT", `[{"name":"P","type":"plex","baseUrl":"http://192.168.1.5:32400","token":"`+msSecret+`","enabled":true}]`)
	var v []MediaServerView
	_ = json.Unmarshal([]byte(out), &v)

	rec, out := msDo(t, h.Test, "POST", `{"id":"`+v[0].ID+`","type":"plex","baseUrl":"http://192.168.1.5:32400/"}`)
	if rec.Code != 200 || ft.got.Token != msSecret || strings.Contains(out, msSecret) {
		t.Fatalf("code=%d tester=%+v body=%s", rec.Code, ft.got, out)
	}
	ft.got = mediaserver.Server{}
	rec, _ = msDo(t, h.Test, "POST", `{"id":"`+v[0].ID+`","type":"plex","baseUrl":"http://192.168.1.77:32400"}`)
	if rec.Code != 400 || ft.got.Token != "" {
		t.Fatalf("saved token was offered to a different host: code=%d tester=%+v", rec.Code, ft.got)
	}
	ft.err = errors.New("plex refused the token (HTTP 401)")
	rec, out = msDo(t, h.Test, "POST", `{"type":"plex","baseUrl":"http://192.168.1.5:32400","token":"x"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(out, "refused") {
		t.Fatalf("code=%d body=%s", rec.Code, out)
	}
}

func TestMediaServersSettingIsSecretAndNotGenericallyReadable(t *testing.T) {
	if !isSecretSetting(SettingMediaServers) {
		t.Fatal("the media server list carries tokens and must be a secret setting")
	}
	if isWritableSecretSetting(SettingMediaServers) {
		t.Fatal("the media server list must only be written through its own handler")
	}
}
