package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/models"
)

// outboxBackoff is the wait after the Nth failed attempt (index N-1). A row
// is given up on once it has failed one more time than the list is long,
// about seven and a half hours after the event.
var outboxBackoff = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	time.Hour,
	6 * time.Hour,
}

const (
	// outboxRetention is how long delivered and failed rows stay in the log.
	outboxRetention = 30 * 24 * time.Hour
	// outboxWriteTimeout bounds one ledger write that must survive the
	// caller's context being cancelled.
	outboxWriteTimeout = 5 * time.Second
	outboxSubjectRunes = 200
)

var errURLNotAllowed = errors.New("url not allowed")

// statusError is a webhook that answered with a non 2xx status.
type statusError struct{ code int }

func (e *statusError) Error() string { return "webhook returned HTTP " + strconv.Itoa(e.code) }

// WithOutbox makes Send record each event in the outbox and return, leaving
// the webhook calls to a background worker that retries failures (#4059).
// Without it Send calls every webhook itself before returning. group, when
// set, lets shutdown cancel and wait for sends in flight.
func (n *Notifier) WithOutbox(repo *db.NotificationDeliveryRepo, group *jobs.Group) *Notifier {
	n.outbox = repo
	n.jobs = group
	return n
}

// enqueue writes one outbox row per target and wakes their workers. The
// event has already happened, so a cancelled caller must not lose it.
func (n *Notifier) enqueue(ctx context.Context, targets []models.Notification, eventType string, payload map[string]interface{}) {
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Error("notifier: failed to encode event", "event", eventType, "error", err)
		return
	}
	var subject string
	for _, key := range []string{"item", "author", "indexerName", "message"} {
		if s, _ := payload[key].(string); s != "" {
			subject = CleanText(httpsec.RedactSecrets(s), outboxSubjectRunes)
			break
		}
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outboxWriteTimeout)
	defer cancel()
	for _, target := range targets {
		if err := n.outbox.Enqueue(wctx, target.ID, eventType, subject, string(body), n.now()); err != nil {
			slog.Error("notifier: failed to queue notification", "id", target.ID, "event", eventType, "error", err)
			continue
		}
		n.wake(target.ID)
	}
}

// DeliverDue trims the log and wakes a worker for every target with a row
// due. It does not wait for the sends. The scheduler calls it every minute,
// which is what drives retries and picks up rows left over from a restart.
func (n *Notifier) DeliverDue(ctx context.Context) {
	if n.outbox == nil {
		return
	}
	if err := n.outbox.Trim(ctx, n.now().Add(-outboxRetention)); err != nil {
		slog.Warn("notifier: failed to trim the delivery log", "error", err)
	}
	ids, err := n.outbox.DueTargets(ctx, n.now())
	if err != nil {
		slog.Error("notifier: failed to read the outbox", "error", err)
		return
	}
	for _, id := range ids {
		n.wake(id)
	}
}

// wake starts the worker for one target unless it is already running. There
// is one per target, so a slow webhook delays only its own rows and two
// workers never send the same row.
func (n *Notifier) wake(id int64) {
	n.mu.Lock()
	if _, running := n.workers[id]; running {
		n.workers[id] = true // look again before exiting
		n.mu.Unlock()
		return
	}
	if n.workers == nil {
		n.workers = map[int64]bool{}
	}
	n.workers[id] = false
	n.inflight.Add(1)
	n.mu.Unlock()

	run := func(ctx context.Context) {
		defer n.inflight.Done()
		for {
			n.drain(ctx, id)
			n.mu.Lock()
			if !n.workers[id] || ctx.Err() != nil {
				delete(n.workers, id)
				n.mu.Unlock()
				return
			}
			n.workers[id] = false
			n.mu.Unlock()
		}
	}
	if n.jobs == nil {
		go run(context.Background())
		return
	}
	if !n.jobs.Go("notification-send", run) {
		// Shutting down. The row stays pending for the next start.
		n.mu.Lock()
		delete(n.workers, id)
		n.mu.Unlock()
		n.inflight.Done()
	}
}

// drain sends one target's due rows, oldest first, and stops at the first
// failure so a target that is down or rate limiting is not hammered with the
// rest of its queue.
func (n *Notifier) drain(ctx context.Context, id int64) {
	for ctx.Err() == nil {
		row, err := n.outbox.NextDue(ctx, id, n.now())
		if err != nil {
			slog.Error("notifier: failed to read the outbox", "id", id, "error", err)
			return
		}
		if row == nil || !n.deliver(ctx, row) {
			return
		}
	}
}

// deliver makes one attempt at row and records the result. It reports
// whether the worker should carry on to the next row. Delivery is at least
// once: a crash between the send and the write sends the event again.
func (n *Notifier) deliver(ctx context.Context, row *models.NotificationDelivery) bool {
	target, err := n.repo.GetByID(ctx, row.NotificationID)
	if err != nil {
		slog.Error("notifier: failed to load notification", "id", row.NotificationID, "error", err)
		return false
	}
	if target == nil {
		// A deleted target takes its rows with it, so this is only a race.
		return false
	}

	var sendErr error
	if target.Enabled {
		var payload map[string]interface{}
		dec := json.NewDecoder(bytes.NewReader([]byte(row.Payload)))
		dec.UseNumber() // keep sizes and ids exactly as they were queued
		if sendErr = dec.Decode(&payload); sendErr == nil {
			sendErr = n.send(ctx, target, payload)
		}
		if sendErr != nil && ctx.Err() != nil {
			// Cut off by shutdown: not an attempt, the row stays due.
			return false
		}
	}

	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outboxWriteTimeout)
	defer cancel()
	keepGoing := true
	switch {
	case !target.Enabled:
		err = n.outbox.MarkFailed(wctx, row.ID, "disabled", 0, false, n.now())
	case sendErr == nil:
		err = n.outbox.MarkDelivered(wctx, row.ID, n.now())
	default:
		keepGoing = false
		code, status := deliveryError(sendErr)
		attempts := row.Attempts + 1
		slog.Error("notifier: failed to send notification",
			"id", target.ID, "name", target.Name, "event", row.EventType, "attempt", attempts, "error", sendErr)
		if attempts > len(outboxBackoff) {
			err = n.outbox.MarkFailed(wctx, row.ID, code, status, true, n.now())
		} else {
			err = n.outbox.MarkRetry(wctx, row.ID, code, status, n.now().Add(outboxBackoff[attempts-1]), n.now())
		}
	}
	if err != nil {
		// Carrying on would pick the same row again at once.
		slog.Error("notifier: failed to record delivery", "id", target.ID, "error", err)
		return false
	}
	return keepGoing
}

// deliveryError reduces a send error to the fixed code the delivery log
// stores. Error text is never stored: it can quote the webhook URL or a
// header, and both can be credentials.
func deliveryError(err error) (code string, status int) {
	var se *statusError
	var ne net.Error
	var ue *url.Error
	switch {
	case errors.As(err, &se):
		return "http_status", se.code
	case errors.Is(err, errURLNotAllowed):
		return "url_not_allowed", 0
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout", 0
	case errors.As(err, &ue):
		return "connection", 0
	}
	return "request", 0
}
