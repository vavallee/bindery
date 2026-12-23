package migrate

import (
	"context"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/jobs"
)

// finishedJobTTL is how long a finished job is held in memory before it is
// evicted, so an abandoned result does not stay pinned forever.
const finishedJobTTL = 30 * time.Minute

// maxFinishedJobs bounds how many finished jobs of one kind are held at once.
// There is at most one per user and only admins import, so this is rarely
// reached.
const maxFinishedJobs = 4

// Background import job states.
const (
	JobIdle      = "idle"
	JobRunning   = "running"
	JobCompleted = "completed"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
)

// JobState is the part of a job's poll shape that every kind of import shares.
type JobState struct {
	Status string `json:"status"`
	// Total and Done count rows.
	Total int `json:"total"`
	Done  int `json:"done"`
	// ExpiresAt is when a completed job is dropped.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	// OtherRunning reports that another user's job is running, which blocks
	// starting one. It carries nothing else about that job.
	OtherRunning bool `json:"otherRunning,omitempty"`
}

type userJob[R any] struct {
	state  JobState
	result R
	cancel context.CancelFunc
	// finishedAt orders eviction; expire is the TTL timer. Both are set when
	// the run ends.
	finishedAt time.Time
	expire     *time.Timer
}

// jobRun does the work of one job and returns its result and how it ended.
type jobRun[R any] func(ctx context.Context, progress func(done int)) (result R, end string)

// userJobs runs one kind of import in the background. Each user has at most
// one job, so one user never sees or touches another's result, and only one
// job of the kind runs at a time. Jobs are in memory only: a restart forgets
// them.
type userJobs[R any] struct {
	name  string
	group *jobs.Group
	// ttl defaults to finishedJobTTL; tests shorten it.
	ttl time.Duration

	mu     sync.Mutex
	byUser map[int64]*userJob[R]
	// busy stays true until the running goroutine has returned.
	busy bool
}

func newUserJobs[R any](name string) *userJobs[R] {
	return &userJobs[R]{name: name, ttl: finishedJobTTL, byUser: map[int64]*userJob[R]{}}
}

// start runs fn in the background as userID's job, replacing that user's
// previous one. ctx must outlive the request that started it (pass
// context.WithoutCancel); the run stops on cancel or shutdown. It reports
// false while any job of this kind is running.
func (u *userJobs[R]) start(ctx context.Context, userID int64, total int, fn jobRun[R]) bool {
	ctx, cancel := context.WithCancel(ctx)
	job := &userJob[R]{cancel: cancel, state: JobState{Status: JobRunning, Total: total}}

	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		cancel()
		return false
	}
	u.busy = true
	u.dropLocked(userID)
	u.byUser[userID] = job
	u.mu.Unlock()

	if u.group == nil {
		go u.run(ctx, userID, job, fn)
		return true
	}
	launched := u.group.Go(u.name, func(lifetime context.Context) {
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		u.run(ctx, userID, job, fn)
	})
	if !launched {
		cancel()
		var none R
		u.mu.Lock()
		defer u.mu.Unlock()
		u.finishLocked(userID, job, JobCancelled, none)
	}
	return true
}

func (u *userJobs[R]) run(ctx context.Context, userID int64, job *userJob[R], fn jobRun[R]) {
	end := JobFailed
	var result R
	defer func() {
		if rec := recover(); rec != nil {
			var none R
			end, result = JobFailed, none
			slog.Error("import job panicked", "job", u.name, "panic", rec, "stack", string(debug.Stack()))
		}
		job.cancel()
		u.mu.Lock()
		defer u.mu.Unlock()
		u.finishLocked(userID, job, end, result)
	}()

	result, end = fn(ctx, func(done int) {
		u.mu.Lock()
		defer u.mu.Unlock()
		job.state.Done = done
	})
}

// finishLocked records how a run ended, starts its TTL and frees the run slot.
// Caller holds u.mu.
func (u *userJobs[R]) finishLocked(userID int64, job *userJob[R], end string, result R) {
	u.busy = false
	job.state.Status = end
	job.result = result
	job.finishedAt = time.Now()
	if end == JobCompleted {
		job.state.Done = job.state.Total
		expires := job.finishedAt.Add(u.ttl)
		job.state.ExpiresAt = &expires
	}
	job.expire = time.AfterFunc(u.ttl, func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		if u.byUser[userID] == job {
			u.dropLocked(userID)
		}
	})

	// Only the job that just ended can take the count past the bound.
	var oldest int64
	var oldestAt time.Time
	finished := 0
	for id, j := range u.byUser {
		if j.state.Status == JobRunning {
			continue
		}
		finished++
		if oldestAt.IsZero() || j.finishedAt.Before(oldestAt) {
			oldest, oldestAt = id, j.finishedAt
		}
	}
	if finished > maxFinishedJobs {
		u.dropLocked(oldest)
	}
}

// dropLocked forgets userID's job and stops its timer, so nothing keeps the
// result alive. Caller holds u.mu.
func (u *userJobs[R]) dropLocked(userID int64) {
	if job := u.byUser[userID]; job != nil {
		if job.expire != nil {
			job.expire.Stop()
		}
		delete(u.byUser, userID)
	}
}

// status returns userID's job, or an idle state when there is none. The result
// is the zero value until the run has ended.
func (u *userJobs[R]) status(userID int64) (JobState, R) {
	u.mu.Lock()
	defer u.mu.Unlock()
	state := JobState{Status: JobIdle}
	var result R
	if job := u.byUser[userID]; job != nil {
		state, result = job.state, job.result
	}
	for other, job := range u.byUser {
		state.OtherRunning = state.OtherRunning || (other != userID && job.state.Status == JobRunning)
	}
	return state, result
}

// stop cancels userID's job if it is running.
func (u *userJobs[R]) stop(userID int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if job := u.byUser[userID]; job != nil && job.state.Status == JobRunning {
		job.cancel()
	}
}

// discard forgets userID's job if it has finished.
func (u *userJobs[R]) discard(userID int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if job := u.byUser[userID]; job != nil && job.state.Status != JobRunning {
		u.dropLocked(userID)
	}
}

// stopOrDiscard cancels userID's running job, or forgets a finished one.
func (u *userJobs[R]) stopOrDiscard(userID int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	job := u.byUser[userID]
	switch {
	case job == nil:
	case job.state.Status == JobRunning:
		job.cancel()
	default:
		u.dropLocked(userID)
	}
}

// stopOthers cancels a job another user is running, since it holds up everyone
// else's.
func (u *userJobs[R]) stopOthers(userID int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for other, job := range u.byUser {
		if other != userID && job.state.Status == JobRunning {
			job.cancel()
		}
	}
}

// take removes and returns userID's result when match accepts it, so it can be
// used only once.
func (u *userJobs[R]) take(userID int64, match func(R) bool) (R, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if job := u.byUser[userID]; job != nil && match(job.result) {
		result := job.result
		u.dropLocked(userID)
		return result, true
	}
	var none R
	return none, false
}
