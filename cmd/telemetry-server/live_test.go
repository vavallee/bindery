package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func livePost(t *testing.T, s *server, id, ip string) {
	t.Helper()
	body, _ := json.Marshal(pingRequest{InstallID: id, Version: "1.15.3", OS: "linux", Arch: "amd64"})
	r := httptest.NewRequest(http.MethodPost, "/api/ping", bytes.NewReader(body))
	r.RemoteAddr = ip + ":1234"
	w := httptest.NewRecorder()
	s.handlePing(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("ping status = %d, body = %s", w.Code, w.Body.String())
	}
}

func liveServer(t *testing.T) *server {
	t.Helper()
	s := newTestServer(t, "v1.15.3")
	s.db.SetMaxOpenConns(1) // each connection to :memory: is its own database
	s.limiter = newRateLimiter(time.Hour, time.Minute)
	s.statsToken = "secret"
	return s
}

func TestLive_Token(t *testing.T) {
	s := liveServer(t)
	for token, want := range map[string]int{"": http.StatusUnauthorized, "Bearer wrong": http.StatusUnauthorized} {
		r := httptest.NewRequest(http.MethodGet, "/api/live", nil)
		r.Header.Set("Authorization", token)
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("token %q: status %d, want %d", token, w.Code, want)
		}
	}
	s.statsToken = ""
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/live", nil))
	if w.Code != http.StatusForbidden {
		t.Errorf("no token configured: status %d, want 403", w.Code)
	}
}

// TestLive_Stream goes through a real connection with the production handler
// chain and a write timeout shorter than the stream.
func TestLive_Stream(t *testing.T) {
	s := liveServer(t)
	a, b := "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	livePost(t, s, a, "198.51.100.1")
	// A restart: the feed is empty, the counts come back from the database.
	s.live = liveFeed{}
	if err := s.startLive(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewUnstartedServer(secureHeaders("", s.routes()))
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/live", nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	next := func(event string) map[string]any {
		t.Helper()
		for lines.Scan() {
			if lines.Text() != "event: "+event {
				continue
			}
			lines.Scan()
			data := strings.TrimPrefix(lines.Text(), "data: ")
			if strings.Contains(data, "1111") || strings.Contains(data, "2222") || strings.Contains(data, "198.51") {
				t.Errorf("%s carries an install id or an address: %s", event, data)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(data), &m); err != nil {
				t.Fatal(err)
			}
			return m
		}
		t.Fatalf("no %s event: %v", event, lines.Err())
		return nil
	}
	counts := func(m map[string]any, pings, fresh float64) {
		t.Helper()
		if d := m["today"].(map[string]any); d["pings"] != pings || d["new"] != fresh {
			t.Errorf("today = %v, want %v pings, %v new", d, pings, fresh)
		}
	}
	first := next("state")
	counts(first, 1, 1)
	if n := len(first["recent"].([]any)); n != 0 {
		t.Errorf("%d recent pings after a restart, want 0", n)
	}
	time.Sleep(300 * time.Millisecond) // past the write timeout
	livePost(t, s, a, "198.51.100.2")
	p := next("ping")
	counts(p, 2, 1)
	if p["new"] != false {
		t.Error("a known install was called new")
	}
	livePost(t, s, b, "198.51.100.3")
	if p = next("ping"); p["new"] != true {
		t.Error("a new install was not called new")
	}
	counts(p, 3, 2)
}

func TestLiveFeed_Limits(t *testing.T) {
	var f liveFeed
	at := time.Date(2026, 12, 29, 23, 30, 0, 0, time.UTC)
	f.begin(at, liveDay{Day: "2026-12-29", Pings: 7, New: 2})
	f.add(at, false)
	f.add(at.Add(45*time.Minute), true) // the next UTC day
	if f.today != (liveDay{Day: "2026-12-30", Pings: 1, New: 1}) {
		t.Errorf("today = %+v after midnight", f.today)
	}
	f.add(at.Add(61*time.Minute), false)
	if len(f.recent) != 2 {
		t.Errorf("%d recent, want the 2 of the last hour", len(f.recent))
	}
	for i := range liveMax + 10 {
		f.add(at.Add(62*time.Minute+time.Duration(i)*time.Millisecond), false)
	}
	if len(f.recent) != liveMax {
		t.Errorf("%d recent, want at most %d", len(f.recent), liveMax)
	}

	var slow chan []byte
	for i := range liveListeners {
		_, ch, ok := f.join(at.Add(2 * time.Hour))
		if !ok {
			t.Fatalf("listener %d refused", i)
		}
		slow = ch
	}
	if _, _, ok := f.join(at.Add(2 * time.Hour)); ok {
		t.Error("one listener too many was let in")
	}
	for range cap(slow) + 1 {
		f.add(at.Add(2*time.Hour), false)
	}
	if len(f.subs) != 0 {
		t.Errorf("%d listeners that never read are still held", len(f.subs))
	}
	f.leave(slow) // must not close it twice
}
