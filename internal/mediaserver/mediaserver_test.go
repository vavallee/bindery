package mediaserver

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

const secret = "s3cr3t-token-value"

type rec struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (r *rec) handler(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.reqs = append(r.reqs, req.Clone(context.Background()))
		r.mu.Unlock()
		h(w, req)
	})
}

func (r *rec) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func TestRefreshEndpointsAndHeaders(t *testing.T) {
	cases := []struct {
		typ, method, path, hdr, want string
	}{
		{TypeJellyfin, "POST", "/Library/Refresh", "Authorization", `MediaBrowser Token="` + secret + `"`},
		{TypeEmby, "POST", "/Library/Refresh", "X-Emby-Token", secret},
		{TypePlex, "GET", "/library/sections/7/refresh", "X-Plex-Token", secret},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			r := &rec{}
			srv := httptest.NewServer(r.handler(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
			defer srv.Close()
			s := Server{ID: "a", Name: "x", Type: c.typ, BaseURL: srv.URL, Token: secret, SectionID: "7", Enabled: true}
			if err := NewClient().Refresh(context.Background(), s); err != nil {
				t.Fatal(err)
			}
			if r.count() != 1 {
				t.Fatalf("requests = %d, want 1", r.count())
			}
			q := r.reqs[0]
			if q.Method != c.method || q.URL.Path != c.path {
				t.Errorf("got %s %s, want %s %s", q.Method, q.URL.Path, c.method, c.path)
			}
			if got := q.Header.Get(c.hdr); got != c.want {
				t.Errorf("%s = %q, want %q", c.hdr, got, c.want)
			}
			if strings.Contains(q.URL.RawQuery, secret) {
				t.Error("token must travel in a header, not the URL")
			}
		})
	}
}

func TestPlexRefreshesEverySectionWhenNoneChosen(t *testing.T) {
	r := &rec{}
	srv := httptest.NewServer(r.handler(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/library/sections" {
			_, _ = w.Write([]byte(`{"MediaContainer":{"Directory":[{"key":"1"},{"key":"4"},{"key":"../x"}]}}`))
		}
	}))
	defer srv.Close()
	s := Server{ID: "a", Name: "p", Type: TypePlex, BaseURL: srv.URL, Token: secret, Enabled: true}
	if err := NewClient().Refresh(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, q := range r.reqs {
		paths = append(paths, q.URL.Path)
	}
	want := "/library/sections,/library/sections/1/refresh,/library/sections/4/refresh"
	if strings.Join(paths, ",") != want {
		t.Errorf("paths = %v, want %s", paths, want)
	}
}

func TestTestUsesAuthenticatedEndpoint(t *testing.T) {
	for typ, path := range map[string]string{TypeJellyfin: "/System/Info", TypeEmby: "/System/Info", TypePlex: "/library/sections"} {
		r := &rec{}
		srv := httptest.NewServer(r.handler(func(w http.ResponseWriter, _ *http.Request) {}))
		s := Server{Name: "n", Type: typ, BaseURL: srv.URL, Token: secret}
		msg, err := NewClient().Test(context.Background(), s)
		srv.Close()
		if err != nil || r.count() != 1 || r.reqs[0].URL.Path != path || r.reqs[0].Method != "GET" {
			t.Errorf("%s: err=%v reqs=%d", typ, err, r.count())
		}
		if strings.Contains(msg, secret) {
			t.Error("message leaks the token")
		}
	}
}

func TestErrorsAndLogsNeverContainToken(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)

	for _, code := range []int{401, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte("echo " + secret))
		}))
		s := Server{ID: "a", Name: "n", Type: TypeEmby, BaseURL: srv.URL, Token: secret, Enabled: true}
		err := NewClient().Refresh(context.Background(), s)
		srv.Close()
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("code %d: err=%v", code, err)
		}
		// Refresher failure path logs too.
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		s.BaseURL = srv2.URL
		rf := NewRefresher(func(context.Context) []Server { return []Server{s} }, NewClient(), time.Millisecond)
		rf.Notify(context.Background())
		rf.wg.Wait()
		srv2.Close()
	}
	// Connection refused: the transport error must not carry the token either.
	s := Server{ID: "a", Name: "n", Type: TypeJellyfin, BaseURL: "http://127.0.0.1:1", Token: secret, Enabled: true}
	rf := NewRefresher(func(context.Context) []Server { return []Server{s} }, NewClient(), time.Millisecond)
	rf.Notify(context.Background())
	rf.wg.Wait()
	if !strings.Contains(buf.String(), "library refresh after import failed") {
		t.Fatalf("expected a failure log, got %q", buf.String())
	}
	if strings.Contains(buf.String(), secret) {
		t.Errorf("log leaks the token: %s", buf.String())
	}
}

type fakeClient struct {
	mu    sync.Mutex
	calls map[string]int
	block chan struct{}
}

func (f *fakeClient) Refresh(ctx context.Context, s Server) error {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[s.ID]++
	f.mu.Unlock()
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (f *fakeClient) n(id string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[id] }

func TestDebounceOneRefreshPerServerPerWindow(t *testing.T) {
	f := &fakeClient{}
	servers := []Server{{ID: "a", Enabled: true}, {ID: "b", Enabled: true}, {ID: "off", Enabled: false}}
	r := NewRefresher(func(context.Context) []Server { return servers }, f, 50*time.Millisecond)
	for i := 0; i < 20; i++ {
		r.Notify(context.Background())
	}
	time.Sleep(200 * time.Millisecond)
	r.Close()
	if f.n("a") != 1 || f.n("b") != 1 || f.n("off") != 0 {
		t.Errorf("calls = %v, want one each for a and b and none for the disabled server", f.calls)
	}
	// A later batch gets its own refresh.
	r2 := NewRefresher(func(context.Context) []Server { return servers }, f, 20*time.Millisecond)
	r2.Notify(context.Background())
	time.Sleep(100 * time.Millisecond)
	r2.Notify(context.Background())
	time.Sleep(100 * time.Millisecond)
	r2.Close()
	if f.n("a") != 3 {
		t.Errorf("a = %d, want 3", f.n("a"))
	}
}

func TestNotifyDoesNotBlockOnSlowServer(t *testing.T) {
	var hits int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	s := Server{ID: "a", Name: "n", Type: TypeEmby, BaseURL: srv.URL, Token: "t", Enabled: true}
	r := NewRefresher(func(context.Context) []Server { return []Server{s} }, NewClient(), time.Millisecond)
	start := time.Now()
	r.Notify(context.Background())
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Errorf("Notify took %v", d)
	}
}

func TestClientTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	c := NewClient()
	c.http.Timeout = 100 * time.Millisecond
	start := time.Now()
	err := c.Refresh(context.Background(), Server{Type: TypeJellyfin, BaseURL: srv.URL, Token: "t"})
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err=%v after %v, want a timeout", err, time.Since(start))
	}
}

func TestRedirectToMetadataRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()
	err := NewClient().Refresh(context.Background(), Server{Type: TypeEmby, BaseURL: srv.URL, Token: secret})
	if err == nil || !strings.Contains(err.Error(), "redirected") {
		t.Fatalf("err = %v, want the redirect refusal", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Error("error leaks token")
	}
}

func TestValidate(t *testing.T) {
	ok := Server{Name: "n", Type: TypePlex, BaseURL: "http://192.168.1.5:32400/", Token: " t ", SectionID: "3"}
	if err := ok.Validate(); err != nil || ok.BaseURL != "http://192.168.1.5:32400" || ok.Token != "t" {
		t.Fatalf("err=%v got=%+v", err, ok)
	}
	bad := []Server{
		{Name: "", Type: TypeEmby, BaseURL: "http://192.168.1.5"},
		{Name: "n", Type: "kodi", BaseURL: "http://192.168.1.5"},
		{Name: "n", Type: TypeEmby, BaseURL: "http://169.254.169.254"},
		{Name: "n", Type: TypeEmby, BaseURL: "ftp://192.168.1.5"},
		{Name: "n", Type: TypePlex, BaseURL: "http://192.168.1.5", SectionID: "1/../2"},
		{Name: "n", Type: TypeEmby, BaseURL: "http://192.168.1.5", Token: "a\nb"},
	}
	for i, b := range bad {
		if err := b.Validate(); err == nil {
			t.Errorf("case %d accepted: %+v", i, b)
		}
	}
	j := Server{Name: "n", Type: TypeJellyfin, BaseURL: "http://192.168.1.5", SectionID: "9"}
	if err := j.Validate(); err != nil {
		t.Fatal(err)
	}
	if j.SectionID != "" {
		t.Error("section id must be dropped for non Plex types")
	}
}

type memSettings struct{ m map[string]string }

func (s *memSettings) Get(_ context.Context, k string) (*models.Setting, error) {
	v, ok := s.m[k]
	if !ok {
		return nil, nil
	}
	return &models.Setting{Key: k, Value: v}, nil
}
func (s *memSettings) Set(_ context.Context, k, v string) error {
	if s.m == nil {
		s.m = map[string]string{}
	}
	s.m[k] = v
	return nil
}

func TestStoreRoundTripAndBadRow(t *testing.T) {
	ms := &memSettings{}
	st := NewStore(ms)
	if got := st.Load(context.Background()); got != nil {
		t.Fatal(got)
	}
	in := []Server{{ID: "a", Name: "n", Type: TypeEmby, BaseURL: "http://192.168.1.5", Token: "t", Enabled: true}}
	if err := st.Save(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got := st.Load(context.Background()); len(got) != 1 || got[0] != in[0] {
		t.Errorf("got %+v", got)
	}
	ms.m[SettingServers] = "{not json"
	if got := st.Load(context.Background()); got != nil {
		t.Errorf("bad row should load as empty, got %+v", got)
	}
}

func TestDefaultClientHasBoundedTimeout(t *testing.T) {
	if got := NewClient().http.Timeout; got <= 0 || got > 15*time.Second {
		t.Fatalf("client timeout = %v, want a bound of at most 15s", got)
	}
}

// A refresh call to the configured server has no legitimate redirect. The
// client must not follow one, so no token reaches a second origin (review of
// #4595: X-Emby-Token and X-Plex-Token were forwarded).
func TestRedirectIsNotFollowedAndSendsNoTokenElsewhere(t *testing.T) {
	for _, typ := range []string{TypeJellyfin, TypeEmby, TypePlex} {
		for _, op := range []string{"refresh", "test", "plexlist"} {
			if op == "plexlist" && typ != TypePlex {
				continue
			}
			t.Run(typ+"/"+op, func(t *testing.T) {
				other := &rec{}
				second := httptest.NewServer(other.handler(func(w http.ResponseWriter, _ *http.Request) {}))
				defer second.Close()
				first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, second.URL+"/landing?X-Plex-Token=x", http.StatusTemporaryRedirect)
				}))
				defer first.Close()
				s := Server{ID: "a", Name: "n", Type: typ, BaseURL: first.URL, Token: secret, Enabled: true}
				var err error
				c := NewClient()
				switch op {
				case "refresh":
					err = c.Refresh(context.Background(), s)
				case "test":
					_, err = c.Test(context.Background(), s)
				case "plexlist":
					_, err = c.plexSectionIDs(context.Background(), s)
				}
				if err == nil {
					t.Fatal("a redirect must be an error")
				}
				if other.count() != 0 {
					t.Fatalf("second server received %d requests, headers %v", other.count(), other.reqs[0].Header)
				}
				for _, bad := range []string{secret, "landing", "X-Plex-Token"} {
					if strings.Contains(err.Error(), bad) {
						t.Errorf("error %q must carry only the Location host, found %q", err, bad)
					}
				}
				if !strings.Contains(err.Error(), "redirect") {
					t.Errorf("error %q should tell the admin the server redirected", err)
				}
			})
		}
	}
}

// The address policy is checked again inside the client, not only at save time.
func TestClientRefusesForbiddenAddressBeforeAnyRequest(t *testing.T) {
	err := NewClient().Refresh(context.Background(), Server{Type: TypeEmby, BaseURL: "http://169.254.169.254", Token: "t"})
	if err == nil || err.Error() != "the media server address is not allowed" {
		t.Fatalf("err = %v, want the re-validation refusal", err)
	}
}

type panicClient struct{ calls atomic.Int32 }

func (p *panicClient) Refresh(context.Context, Server) error {
	if p.calls.Add(1) == 1 {
		panic("boom")
	}
	return nil
}

func TestPanickingClientDoesNotCrashAndLaterRefreshesRun(t *testing.T) {
	pc := &panicClient{}
	srv := []Server{{ID: "a", Name: "n", Enabled: true}}
	r := NewRefresher(func(context.Context) []Server { return srv }, pc, time.Millisecond)
	r.Notify(context.Background())
	r.wg.Wait()
	r.Notify(context.Background())
	r.wg.Wait()
	if pc.calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2: the second refresh must still run", pc.calls.Load())
	}
}

func TestPanickingLoadDoesNotPanicNotifyOrFire(t *testing.T) {
	var n atomic.Int32
	f := &fakeClient{}
	r := NewRefresher(func(context.Context) []Server {
		if n.Add(1) == 1 {
			panic("load boom")
		}
		return []Server{{ID: "a", Enabled: true}}
	}, f, time.Millisecond)
	r.Notify(context.Background()) // first load panics inside Notify
	r.Notify(context.Background())
	r.wg.Wait()
	if f.n("a") != 1 {
		t.Fatalf("calls = %d, want 1 after the panicking load", f.n("a"))
	}
	// A load that panics when the timer fires.
	var m atomic.Int32
	r2 := NewRefresher(func(context.Context) []Server {
		if m.Add(1) == 2 {
			panic("fire load boom")
		}
		return []Server{{ID: "b", Enabled: true}}
	}, f, time.Millisecond)
	r2.Notify(context.Background())
	r2.wg.Wait()
	r2.Notify(context.Background())
	r2.wg.Wait()
	if f.n("b") != 1 {
		t.Fatalf("b calls = %d, want 1", f.n("b"))
	}
}

func TestServerDisabledDuringWindowIsNotRefreshed(t *testing.T) {
	f := &fakeClient{}
	var disabled atomic.Bool
	r := NewRefresher(func(context.Context) []Server {
		return []Server{{ID: "a", Enabled: !disabled.Load()}}
	}, f, 50*time.Millisecond)
	r.Notify(context.Background())
	disabled.Store(true)
	r.wg.Wait()
	if f.n("a") != 0 {
		t.Fatalf("a disabled server was refreshed %d times", f.n("a"))
	}
}

func TestValidateRejectsUserinfo(t *testing.T) {
	s := Server{Name: "n", Type: TypeEmby, BaseURL: "http://user:pw@192.168.1.5:8096", Token: "t"}
	err := s.Validate()
	if err == nil || strings.Contains(err.Error(), "pw") {
		t.Fatalf("err = %v, want a refusal that does not echo the password", err)
	}
}
