package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	liveKeep      = time.Hour        // how far back a new listener is told about
	liveMax       = 5000             // most pings remembered, whatever their age
	liveListeners = 8                // most open connections to /api/live
	liveBeat      = 20 * time.Second // keeps proxies from closing a quiet connection
)

// livePing is one accepted ping. It says when, and whether the install was new;
// nothing that could tell installs apart.
type livePing struct {
	At  int64 `json:"at"` // Unix milliseconds
	New bool  `json:"new"`
}

// liveDay is the running count of one UTC day.
type liveDay struct {
	Day   string `json:"day"`
	Pings int    `json:"pings"`
	New   int    `json:"new"`
}

// liveFeed tells listeners of /api/live about pings as they are accepted. The
// recent pings are only in memory; the day's counts start from the database, so
// a restart does not lose them. The zero value is ready to use.
type liveFeed struct {
	mu     sync.Mutex
	since  int64 // when this process began to listen
	recent []livePing
	today  liveDay
	subs   map[chan []byte]struct{}
}

// begin sets the counts of the current day.
func (f *liveFeed) begin(now time.Time, today liveDay) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.since, f.today = now.UnixMilli(), today
}

// roll starts a new count when the UTC day has changed. f.mu must be held.
func (f *liveFeed) roll(now time.Time) {
	if day := now.UTC().Format("2006-01-02"); day != f.today.Day {
		f.today = liveDay{Day: day}
	}
}

func (f *liveFeed) add(now time.Time, isNew bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.roll(now)
	f.today.Pings++
	if isNew {
		f.today.New++
	}
	p := livePing{At: now.UnixMilli(), New: isNew}
	f.recent = append(f.recent, p)
	f.trim(now)
	msg, err := json.Marshal(struct {
		livePing
		Today liveDay `json:"today"`
	}{p, f.today})
	if err != nil {
		return
	}
	for ch := range f.subs {
		select {
		case ch <- msg:
		default: // too slow: end its connection, it gets the full picture when it returns
			delete(f.subs, ch)
			close(ch)
		}
	}
}

// trim forgets what is older than liveKeep. f.mu must be held.
func (f *liveFeed) trim(now time.Time) {
	cut, from := now.Add(-liveKeep).UnixMilli(), max(0, len(f.recent)-liveMax)
	for from < len(f.recent) && f.recent[from].At < cut {
		from++
	}
	f.recent = append(f.recent[:0], f.recent[from:]...)
}

// join returns the state so far and a channel of everything after it.
func (f *liveFeed) join(now time.Time) (first []byte, ch chan []byte, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subs) >= liveListeners {
		return nil, nil, false
	}
	f.roll(now)
	f.trim(now)
	first, err := json.Marshal(map[string]any{"now": now.UnixMilli(), "since": f.since, "today": f.today, "recent": append([]livePing{}, f.recent...)})
	if err != nil {
		return nil, nil, false
	}
	ch = make(chan []byte, 64)
	if f.subs == nil {
		f.subs = map[chan []byte]struct{}{}
	}
	f.subs[ch] = struct{}{}
	return first, ch, true
}

func (f *liveFeed) leave(ch chan []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.subs[ch]; ok {
		delete(f.subs, ch)
		close(ch)
	}
}

// startLive reads today's counts. Call it before the first ping is accepted.
func (s *server) startLive(ctx context.Context, now time.Time) error {
	t := liveDay{Day: now.UTC().Format("2006-01-02")}
	err := s.db.QueryRowContext(ctx, `
		SELECT (SELECT COALESCE(SUM(pings), 0) FROM daily_country WHERE day = ?),
		       (SELECT COUNT(*) FROM installs WHERE substr(first_seen, 1, 10) = ?)`, t.Day, t.Day).Scan(&t.Pings, &t.New)
	s.live.begin(now, t)
	return err
}

// handleLive is GET /api/live: server-sent events, for whoever holds the stats
// token. A "state" event comes first, then a "ping" event per accepted ping.
func (s *server) handleLive(w http.ResponseWriter, r *http.Request) {
	if s.statsToken == "" {
		http.Error(w, "stats endpoint not configured", http.StatusForbidden)
		return
	}
	if !s.statsTokenValid(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	first, ch, ok := s.live.join(time.Now())
	if !ok {
		http.Error(w, "too many listeners", http.StatusServiceUnavailable)
		return
	}
	defer s.live.leave(ch)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	send := func(text string) bool {
		// The server's WriteTimeout covers a whole response; this one has no end.
		if err := rc.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			slog.Debug("live: write deadline", "error", err)
		}
		if _, err := fmt.Fprint(w, text); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("event: state\ndata: " + string(first) + "\n\n") {
		return
	}
	beat := time.NewTicker(liveBeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if !send(": still here\n\n") {
				return
			}
		case msg, open := <-ch:
			if !open || !send("event: ping\ndata: "+string(msg)+"\n\n") {
				return
			}
		}
	}
}
