package scheduler

import (
	"context"
	"testing"
	"time"
)

// TestLastSuccess_RecordsCleanRunsOnly registers jobs through addJob, the
// path Start uses, runs them, and checks the in memory map the dashboard
// health list reads: a clean run is stamped with its interval, a panicking
// run is not, and a job that never ran is absent from LastSuccess but still
// listed with its interval in JobStatuses.
func TestLastSuccess_RecordsCleanRunsOnly(t *testing.T) {
	// One job per scheduler: cron.Entries sorts by next run time, which is
	// zero for every entry before Start, so with several jobs its order would
	// not say which entry is which.
	single := func(spec, name string, fn func(), runIt bool) *Scheduler {
		t.Helper()
		s := New(context.Background(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		s.addJob(spec, name, fn)
		if runIt {
			s.cron.Entries()[0].Job.Run()
		}
		return s
	}

	before := time.Now()
	ok := single("@every 5m", "ok-job", func() {}, true)
	if got, present := ok.LastSuccess()["ok-job"]; !present || got.Before(before) {
		t.Errorf("ok-job last success = %v (present %v), want a time at or after %v", got, present, before)
	}
	if got := ok.JobStatuses()["ok-job"].Interval; got != 5*time.Minute {
		t.Errorf("ok-job interval = %v, want 5m", got)
	}

	panicky := single("@every 1h", "panic-job", func() { panic("boom") }, true)
	if _, present := panicky.LastSuccess()["panic-job"]; present {
		t.Error("a panicking run recorded a last success")
	}
	if got := panicky.JobStatuses()["panic-job"].Interval; got != time.Hour {
		t.Errorf("panic-job interval = %v, want 1h", got)
	}

	idle := single("@every 6h", "idle-job", func() {}, false)
	if _, present := idle.LastSuccess()["idle-job"]; present {
		t.Error("a job that never ran recorded a last success")
	}
	if got := idle.JobStatuses()["idle-job"].Interval; got != 6*time.Hour {
		t.Errorf("idle-job interval = %v, want 6h", got)
	}
}

func TestLastSuccess_BadSpecIsNotTracked(t *testing.T) {
	s := New(context.Background(), nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	s.addJob("not a spec", "broken", func() {})
	if _, ok := s.JobStatuses()["broken"]; ok {
		t.Error("a job cron refused was still tracked")
	}
}

func TestStartedAt_SetByStartOnly(t *testing.T) {
	var s Scheduler
	if !s.StartedAt().IsZero() {
		t.Fatal("StartedAt set before Start")
	}
	now := time.Now()
	s.jobs.markStarted(now)
	s.jobs.markStarted(now.Add(time.Hour))
	if !s.StartedAt().Equal(now) {
		t.Errorf("StartedAt = %v, want the first mark %v", s.StartedAt(), now)
	}
}

func TestEveryInterval(t *testing.T) {
	for spec, want := range map[string]time.Duration{
		"@every 15s":     15 * time.Second,
		"@every 12h0m0s": 12 * time.Hour,
		"@daily":         0,
		"0 0 * * * *":    0,
		"@every nope":    0,
		"@every -1h":     0,
	} {
		if got := everyInterval(spec); got != want {
			t.Errorf("everyInterval(%q) = %v, want %v", spec, got, want)
		}
	}
}
