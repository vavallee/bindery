package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNormalizeCountry(t *testing.T) {
	for in, want := range map[string]string{
		"US": "US", "CA": "CA", "XX": "XX", "T1": "T1",
		"": "XX", "u": "XX", "us": "XX", "USA": "XX", "1A": "XX", "U-": "XX", " U": "XX",
	} {
		if got := normalizeCountry(in); got != want {
			t.Errorf("normalizeCountry(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestClientCountry_OnlyTrustedPeers(t *testing.T) {
	_, edge, _ := net.ParseCIDR("203.0.113.0/24")
	trusted := []*net.IPNet{edge}
	mk := func(remote, header string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/ping", nil)
		r.RemoteAddr = remote
		if header != "" {
			r.Header.Set("CF-IPCountry", header)
		}
		return r
	}
	if got := clientCountry(mk("203.0.113.5:1000", "BR"), trusted); got != "BR" {
		t.Errorf("trusted peer: got %q, want BR", got)
	}
	if got := clientCountry(mk("198.51.100.9:1000", "BR"), trusted); got != "XX" {
		t.Errorf("untrusted peer must not set the country: got %q, want XX", got)
	}
	if got := clientCountry(mk("203.0.113.5:1000", ""), trusted); got != "XX" {
		t.Errorf("missing header: got %q, want XX", got)
	}
	if got := clientCountry(mk("203.0.113.5:1000", "brazil"), trusted); got != "XX" {
		t.Errorf("malformed header: got %q, want XX", got)
	}
	if got := clientCountry(mk("203.0.113.5:1000", "BR"), nil); got != "XX" {
		t.Errorf("no trusted proxies configured: got %q, want XX", got)
	}
}

// TestHandlePing_CountsCountries pins the counters: pings counts every accepted
// request, installs counts an install once per day per country, and the table
// has no column that could hold an install_id or an IP.
func TestHandlePing_CountsCountries(t *testing.T) {
	s := newTestServer(t, "v1.15.3")
	s.limiter = newRateLimiter(time.Hour, time.Minute)
	_, edge, _ := net.ParseCIDR("203.0.113.0/24")
	s.trustedProxies = []*net.IPNet{edge}

	ping := func(id, country, client string) {
		t.Helper()
		body, _ := json.Marshal(pingRequest{InstallID: id, Version: "1.15.3", OS: "linux", Arch: "amd64"})
		r := httptest.NewRequest(http.MethodPost, "/api/ping", bytes.NewReader(body))
		r.RemoteAddr = "203.0.113.5:1234"
		r.Header.Set("X-Real-Ip", client) // distinct client IPs bypass the per-IP rate limit
		if country != "" {
			r.Header.Set("CF-IPCountry", country)
		}
		w := httptest.NewRecorder()
		s.handlePing(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("ping status = %d, body = %s", w.Code, w.Body.String())
		}
	}
	a := "11111111-1111-1111-1111-111111111111"
	b := "22222222-2222-2222-2222-222222222222"
	ping(a, "BR", "198.51.100.1")
	ping(a, "BR", "198.51.100.2") // same install, same day, same country: pings +1, installs +0
	ping(b, "BR", "198.51.100.3")
	ping(b, "SG", "198.51.100.4") // same install, second country, same day: pings only; installs stays with the first
	ping(a, "", "198.51.100.5")   // no header: XX

	today := time.Now().UTC().Format("2006-01-02")
	got := map[string][2]int{}
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT country, pings, installs FROM daily_country WHERE day = ?`, today)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	defer func() {
		if err := rows.Err(); err != nil {
			t.Error(err)
		}
	}()
	for rows.Next() {
		var c string
		var p, i int
		if err := rows.Scan(&c, &p, &i); err != nil {
			t.Fatal(err)
		}
		got[c] = [2]int{p, i}
	}
	want := map[string][2]int{"BR": {3, 2}, "SG": {1, 0}, "XX": {1, 0}}
	for c, w := range want {
		if got[c] != w {
			t.Errorf("country %s: pings/installs = %v, want %v", c, got[c], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("countries = %v, want exactly %v", got, want)
	}

	cols, err := s.db.QueryContext(context.Background(), `SELECT name FROM pragma_table_info('daily_country')`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cols.Close() }()
	defer func() {
		if err := cols.Err(); err != nil {
			t.Error(err)
		}
	}()
	for cols.Next() {
		var n string
		_ = cols.Scan(&n)
		switch n {
		case "day", "country", "pings", "installs":
		default:
			t.Errorf("unexpected daily_country column %q: it must not hold an install_id or an IP", n)
		}
	}
}

// TestHandlePing_LogDoesNotCarryCountry pins that the ping log line, which sits
// next to the first characters of the install_id and is kept by the operator's
// log system, carries neither the country nor a client IP. The country lives
// only in the daily_country counters, which have no install_id.
func TestHandlePing_LogDoesNotCarryCountry(t *testing.T) {
	s := newTestServer(t, "v1.15.3")
	s.limiter = newRateLimiter(time.Hour, time.Minute)
	_, edge, _ := net.ParseCIDR("203.0.113.0/24")
	s.trustedProxies = []*net.IPNet{edge}

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	body, _ := json.Marshal(pingRequest{
		InstallID: "11111111-1111-1111-1111-111111111111", Version: "1.15.3", OS: "linux", Arch: "amd64",
	})
	r := httptest.NewRequest(http.MethodPost, "/api/ping", bytes.NewReader(body))
	r.RemoteAddr = "203.0.113.5:1234"
	r.Header.Set("X-Real-Ip", "198.51.100.77")
	r.Header.Set("CF-IPCountry", "SG")
	w := httptest.NewRecorder()
	s.handlePing(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("ping status = %d", w.Code)
	}
	got := logs.String()
	if !strings.Contains(got, "msg=ping") {
		t.Fatalf("log = %q, want a ping line", got)
	}
	if strings.Contains(got, "country") || strings.Contains(got, "SG") {
		t.Errorf("log = %q carries the country", got)
	}
	for _, ip := range []string{"198.51.100.77", "203.0.113.5"} {
		if strings.Contains(got, ip) {
			t.Errorf("log = %q contains an IP address (%s)", got, ip)
		}
	}
}
