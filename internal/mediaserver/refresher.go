package mediaserver

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/httpsec"
)

// DefaultWindow is how long the first import after a quiet period waits so a
// batch of imports collapses into one refresh per server.
const DefaultWindow = 30 * time.Second

// refreshClient is what the Refresher needs from Client.
type refreshClient interface {
	Refresh(ctx context.Context, s Server) error
}

// Refresher debounces library refreshes. Notify never blocks and never
// returns an error: the import that called it must not wait on, or fail
// because of, a media server.
type Refresher struct {
	load   func(ctx context.Context) []Server
	client refreshClient
	window time.Duration

	mu      sync.Mutex
	pending map[string]*time.Timer
	closed  bool
	wg      sync.WaitGroup
}

// NewRefresher returns a Refresher. load is called when a refresh fires, so
// settings changes apply without a restart. window <= 0 uses DefaultWindow.
func NewRefresher(load func(ctx context.Context) []Server, client refreshClient, window time.Duration) *Refresher {
	if window <= 0 {
		window = DefaultWindow
	}
	return &Refresher{load: load, client: client, window: window, pending: map[string]*time.Timer{}}
}

// Notify records that a book was imported. Each enabled server gets one
// refresh, window after the first Notify that finds none pending.
func (r *Refresher) Notify(ctx context.Context) {
	if r == nil {
		return
	}
	servers := r.safeLoad(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for _, s := range servers {
		if !s.Enabled || s.ID == "" {
			continue
		}
		if _, ok := r.pending[s.ID]; ok {
			continue
		}
		id := s.ID
		r.wg.Add(1)
		r.pending[id] = time.AfterFunc(r.window, func() { r.fire(id) })
	}
}

// safeLoad runs the loader and turns a panic into an empty list, so a bad
// settings row can never reach the importer or the timer goroutine.
func (r *Refresher) safeLoad(ctx context.Context) (servers []Server) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("mediaserver: loading the server list panicked", "panic", rec)
			servers = nil
		}
	}()
	return r.load(ctx)
}

func (r *Refresher) fire(id string) {
	defer r.wg.Done()
	// A panic here would end the whole process: nothing above a timer
	// goroutine can catch it.
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("mediaserver: library refresh panicked", "panic", rec)
		}
	}()
	r.mu.Lock()
	delete(r.pending, id)
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return
	}
	// Re-read so a server removed or disabled during the window is skipped.
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout*3)
	defer cancel()
	for _, s := range r.safeLoad(ctx) {
		if s.ID != id || !s.Enabled {
			continue
		}
		if err := r.client.Refresh(ctx, s); err != nil {
			slog.Warn("mediaserver: library refresh after import failed", "server", s.Name, "type", s.Type, "baseURL", httpsec.StripURLSecrets(s.BaseURL), "error", err)
			return
		}
		slog.Info("mediaserver: requested library refresh after import", "server", s.Name, "type", s.Type)
		return
	}
}

// Close drops refreshes still waiting out their window and waits for the ones
// in flight.
func (r *Refresher) Close() {
	r.mu.Lock()
	r.closed = true
	for id, t := range r.pending {
		if t.Stop() {
			r.wg.Done()
		}
		delete(r.pending, id)
	}
	r.mu.Unlock()
	r.wg.Wait()
}
