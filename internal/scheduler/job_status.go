package scheduler

import (
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/metrics"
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

// runJob wraps a cron callback so each invocation is recorded via the
// metrics package — duration, completion count, and panic count. Jobs that
// panic are recovered here so a single buggy job doesn't tear down the
// scheduler goroutine; the panic is logged and counted with result="panic".
func runJob(name string, fn func()) func() {
	return runTrackedJob(name, fn, nil)
}

// runTrackedJob is runJob that also hands a clean run's completion time to
// onSuccess, for the in memory last success map the health list reads. A
// panicking run does not call it, the same rule as the gauge.
func runTrackedJob(name string, fn func(), onSuccess func(name string, at time.Time)) func() {
	return func() {
		start := time.Now()
		result := "ok"
		defer func() {
			if r := recover(); r != nil {
				result = "panic"
				slog.Error("scheduler job panicked", "job", name, "panic", r)
			}
			metrics.ObserveSchedulerRun(name, result, time.Since(start))
			if result == "ok" && onSuccess != nil {
				onSuccess(name, time.Now())
			}
		}()
		fn()
	}
}

// addJob registers fn under name on spec, wrapped by runJob. A spec cron
// cannot parse is logged with the job name and the job is skipped; it never
// panics, so one bad interval cannot take the other jobs down with it.
func (s *Scheduler) addJob(spec, name string, fn func()) {
	if _, err := s.cron.AddFunc(spec, runTrackedJob(name, fn, s.jobs.succeeded)); err != nil {
		slog.Error("scheduler: could not register job", "job", name, "spec", spec, "error", err)
		return
	}
	s.jobs.register(name, everyInterval(spec))
}
