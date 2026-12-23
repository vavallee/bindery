package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type countingBackup struct{ runs atomic.Int32 }

func (c *countingBackup) Run(context.Context) { c.runs.Add(1) }

// The scheduled backup is registered as an hourly job and also runs once at
// startup (#4425).
func TestStart_RegistersScheduledBackup(t *testing.T) {
	b := &countingBackup{}
	s := New(context.Background(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	s.WithBackups(b)
	s.Start()
	s.Stop()

	if got := s.JobStatuses()["scheduled-backup"].Interval; got != time.Hour {
		t.Errorf("interval = %v, want 1h", got)
	}
	if got := b.runs.Load(); got != 1 {
		t.Errorf("startup runs = %d, want 1", got)
	}
}
