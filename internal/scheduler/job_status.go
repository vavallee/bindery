package scheduler

import (
	"strings"
	"sync"
	"time"
)

// JobStatus is what the dashboard health list needs to know about one
// registered job: how often it is meant to run and when it last finished
// without panicking. LastSuccess is zero for a job that has not completed a
// clean run since the process started.
type JobStatus struct {
	Interval    time.Duration
	LastSuccess time.Time
}

// jobTracker records, per job, its interval (at registration) and its last
// clean completion (in runJob, beside the
// bindery_scheduler_last_success_timestamp_seconds gauge). It is in memory
// only: a restart forgets it, which is why the health check also asks how
// long the process has been up.
type jobTracker struct {
	mu        sync.Mutex
	startedAt time.Time
	jobs      map[string]JobStatus
}

func (t *jobTracker) register(name string, interval time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.jobs == nil {
		t.jobs = make(map[string]JobStatus)
	}
	st := t.jobs[name]
	st.Interval = interval
	t.jobs[name] = st
}

func (t *jobTracker) succeeded(name string, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.jobs == nil {
		t.jobs = make(map[string]JobStatus)
	}
	st := t.jobs[name]
	st.LastSuccess = at
	t.jobs[name] = st
}

func (t *jobTracker) markStarted(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.startedAt.IsZero() {
		t.startedAt = at
	}
}

// LastSuccess returns when each job last completed a clean run. Jobs that
// have not yet succeeded since the process started are left out.
func (s *Scheduler) LastSuccess() map[string]time.Time {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	out := make(map[string]time.Time, len(s.jobs.jobs))
	for name, st := range s.jobs.jobs {
		if !st.LastSuccess.IsZero() {
			out[name] = st.LastSuccess
		}
	}
	return out
}

// JobStatuses returns every registered job with its interval and last clean
// run. A copy, safe to keep.
func (s *Scheduler) JobStatuses() map[string]JobStatus {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	out := make(map[string]JobStatus, len(s.jobs.jobs))
	for name, st := range s.jobs.jobs {
		out[name] = st
	}
	return out
}

// StartedAt is when Start ran, or zero before it has.
func (s *Scheduler) StartedAt() time.Time {
	s.jobs.mu.Lock()
	defer s.jobs.mu.Unlock()
	return s.jobs.startedAt
}

// everyInterval reads the interval out of a "@every <duration>" cron spec.
// Any other spec form returns 0, which the health check treats as "no
// cadence to compare against" and skips.
func everyInterval(spec string) time.Duration {
	rest, ok := strings.CutPrefix(spec, "@every ")
	if !ok {
		return 0
	}
	d, err := time.ParseDuration(strings.TrimSpace(rest))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}
