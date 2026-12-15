package bne

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPacerSpacesStarts(t *testing.T) {
	const interval = 30 * time.Millisecond
	p := newPacer(interval, 2)
	begin := time.Now()
	for range 3 {
		release, err := p.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	if got := time.Since(begin); got < 2*interval {
		t.Errorf("3 starts took %v, want at least %v", got, 2*interval)
	}
}

func TestPacerHonoursContext(t *testing.T) {
	p := newPacer(time.Hour, 2)
	release, err := p.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	release()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := p.acquire(ctx); !errors.Is(err, errPaced) {
		t.Errorf("past deadline: %v, want errPaced", err)
	}

	cancelled, stop := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, stop)
	if _, err := p.acquire(cancelled); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel while waiting: %v", err)
	}
	if len(p.slots) != 0 {
		t.Errorf("%d slots still held", len(p.slots))
	}
}

func TestNewClientsShareOnePacer(t *testing.T) {
	a, b := New(), New()
	ta, _ := a.http.Transport.(*pacedTransport)
	tb, _ := b.http.Transport.(*pacedTransport)
	if ta == nil || tb == nil || ta.pacer != tb.pacer || ta.pacer.interval < time.Second {
		t.Error("clients do not share a pacer of at most one request a second")
	}
}
