// Package notifier dispatches webhook notifications for grab, import,
// failure, and health events to user-configured HTTP endpoints.
package notifier

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/useragent"
)

const (
	EventGrabbed        = "grabbed"
	EventBookImported   = "bookImported"
	EventDownloadFailed = "downloadFailed"
	EventHealth         = "health"
	EventUpgrade        = "upgrade"
	// EventBookAnnounced fires once per author run when a refresh or the
	// scheduled discovery job adds books to an author whose catalogue was
	// already populated (#2236). The payload lists the books; the rule and
	// the payload shape live in internal/api/author_discovery.go.
	EventBookAnnounced  = "bookAnnounced"
	EventRequestCreated = "requestCreated"
)

// normalizeEventPayload gives every event a consistent, human-readable shape so
// relays that render without a template (ntfy, Apprise) read well, and so a
// template can branch on the event (#1323). It sets `title` to *what happened*
// (the event) and `message` to *the subject*, mirroring the Sonarr/Radarr shape
// — previously `title` carried the item and `message` was often absent, so the
// notification showed the same string twice and never said what occurred. The
// original item name is preserved under `item`, and `eventType` is added to
// every payload (not just `test`) so templates can key off it. All original
// fields (size, format, path, status, clientId, …) are kept for templaters, and
// `format` is additionally mirrored to `mediaFormat` because Apprise reserves
// the `format` key — see send(), which drops it for Apprise targets only (#1886).
func normalizeEventPayload(eventType string, payload map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(payload)+3)
	for k, v := range payload {
		out[k] = v
	}
	out["eventType"] = eventType

	item, _ := out["title"].(string)
	if item != "" {
		out["item"] = item
	}
	msg, _ := out["message"].(string)
	author, _ := out["author"].(string)
	format, _ := out["format"].(string)
	status, _ := out["status"].(string)

	var title, body string
	switch eventType {
	case EventGrabbed:
		title, body = "Release Grabbed", item
		if author != "" {
			body = item + " · " + author
		}
	case EventBookImported:
		title, body = "Book Imported", item
		if format != "" {
			body = item + " (" + format + ")"
		}
	case EventUpgrade:
		title, body = "Book Upgraded", item
		if format != "" {
			body = item + " (" + format + ")"
		}
	case EventDownloadFailed:
		title = "Download Failed"
		switch {
		case item != "" && msg != "":
			body = item + ": " + msg
		case item != "":
			body = item
		default:
			body = msg
		}
	case EventHealth:
		// EventHealth covers both halves of "a configured service stopped
		// working": download clients (#849) and indexers (#1935). They are the
		// same event to a user's notification rules, so they share the enum and
		// the payload says which one this is.
		title = "Download Client Unhealthy"
		if name, ok := payload["indexerName"].(string); ok {
			title = "Indexer Unhealthy"
			if name != "" {
				title = "Indexer Unhealthy: " + name
			}
		} else if _, ok := payload["indexerId"]; ok {
			title = "Indexer Unhealthy"
		}
		if body = msg; body == "" {
			body = status
		}
	case EventBookAnnounced:
		// The api package sends the author's name and the joined titles as
		// message, both already run through SafeText, because provider text
		// reaches this payload unreviewed.
		title = "New Books Found"
		if count, ok := payload["count"].(int); ok && count == 1 {
			title = "New Book Found"
		}
		switch {
		case author != "" && msg != "":
			body = author + ": " + msg
		case author != "":
			body = author
		default:
			body = msg
		}
	case EventRequestCreated:
		// A requester asked for a book or an author. The API sanitises the
		// text before it gets here (see requestCreatedPayload in
		// internal/api), since titles come from an editable provider.
		title = "Book Requested"
		switch kind, _ := payload["kind"].(string); kind {
		case "author":
			title = "Author Requested"
		case "book_removal":
			title = "Book Removal Requested"
		}
		body = item
		if author != "" && author != item {
			body = item + " · " + author
		}
		if user, _ := payload["username"].(string); user != "" {
			body += " (requested by " + user + ")"
		}
	case "test":
		title = "Bindery Test"
		if body = msg; body == "" {
			body = "Bindery notification test"
		}
	default:
		title, body = item, msg
	}
	// "format" is a reserved field in Apprise's REST payload: it names the body's
	// markup (text/html/markdown) and anything else is rejected with HTTP 400
	// before the notification is dispatched. Our media format
	// ("ebook"/"audiobook") travels under exactly that key, so every import and
	// upgrade webhook failed on Apprise while grab/failure/health — the events
	// carrying no "format" — went through (#1886).
	//
	// Mirror it to "mediaFormat" rather than renaming it. "format" is a
	// documented payload field (docs/API.md) that every non-Apprise consumer
	// receives today, and dropping it here would break their templates to fix a
	// third party's key collision. The collision is resolved per-target in send()
	// instead, which is where the other Apprise accommodation already lives.
	if v, ok := out["format"]; ok {
		out["mediaFormat"] = v
	}

	out["title"] = title
	out["message"] = body
	return out
}

// isAppriseTarget reports whether raw looks like an apprise-api notify endpoint.
//
// apprise-api serves its notify handler at /notify, /notify/<config-key> and
// /notify/apprise (stateless), so the leading path segment is the signal. This
// is a heuristic and deliberately a narrow one: it decides only whether to strip
// the reserved "format" key, so a false positive costs a non-Apprise webhook one
// documented field it still receives as "mediaFormat", and a false negative
// leaves that target exactly as it is today. Nothing else branches on it.
//
// A per-notification setting would be exact, but it is config surface the user
// has to know to switch on to fix a failure whose error message names neither
// Bindery nor the field (#1886).
func isAppriseTarget(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if strings.EqualFold(segment, "notify") {
			return true
		}
	}
	return false
}

// ntfyRootURL strips a topic URL (https://ntfy.sh/mytopic) down to the server
// root (https://ntfy.sh/) so a JSON body with a "topic" field publishes
// natively. Returns raw unchanged if it can't be parsed.
func ntfyRootURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.Path = "/"
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

// Notifier dispatches webhook notifications for Bindery events.
type Notifier struct {
	repo *db.NotificationRepo
	http *http.Client
	// validate is the SSRF guard applied before every send. Overridable so
	// tests can point at httptest.NewServer (which binds on loopback and
	// would otherwise be rejected by the production validator).
	validate func(url string) error

	// outbox is nil until WithOutbox; the rest drives it (see outbox.go).
	outbox   *db.NotificationDeliveryRepo
	jobs     *jobs.Group
	now      func() time.Time
	mu       sync.Mutex
	workers  map[int64]bool // running target workers; true means look again
	inflight sync.WaitGroup
}

// New creates a Notifier backed by the given repo.
func New(repo *db.NotificationRepo) *Notifier {
	policy := httpsec.PolicyFromEnv(httpsec.PolicyStrict, "BINDERY_NOTIFICATIONS_ALLOW_PRIVATE")
	return &Notifier{
		repo: repo,
		now:  time.Now,
		http: &http.Client{
			Timeout:   10 * time.Second,
			Transport: guardedTransport(policy),
			// Re-validate every redirect hop. The up-front validate only checks
			// the configured URL; a webhook host that passes it could otherwise
			// 302 into loopback / RFC1918 / cloud-metadata and have Bindery
			// follow it blindly.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("%w: too many redirects", errRedirectBlocked)
				}
				if err := httpsec.ValidateOutboundURL(req.URL.String(), policy); err != nil {
					return fmt.Errorf("%w: %w", errRedirectBlocked, err)
				}
				return nil
			},
		},
		validate: func(u string) error {
			return httpsec.ValidateOutboundURL(u, policy)
		},
	}
}

// guardedTransport installs a per-dial SSRF-revalidating DialContext, closing
// the DNS-rebind TOCTOU between the up-front validate and the actual connect.
// Under an outbound proxy the dial to the proxy itself is exempt and a
// bypass-listed (direct) destination is checked.
func guardedTransport(policy httpsec.Policy) http.RoundTripper {
	return httpsec.GuardedTransport(policy)
}

// SetValidator overrides the SSRF validator. Intended for tests that need to
// target httptest.NewServer (loopback). Pass nil to disable validation.
func (n *Notifier) SetValidator(fn func(string) error) {
	n.validate = fn
}

// Send loads all enabled notifications and filters by eventType. With an
// outbox (WithOutbox) it queues the event for each match and returns without
// waiting on any webhook; without one it calls each webhook in turn.
func (n *Notifier) Send(ctx context.Context, eventType string, payload map[string]interface{}) {
	// The event has already happened: a caller that is being cancelled must
	// not lose it before it reaches the outbox.
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), outboxWriteTimeout)
	notifications, err := n.repo.List(lctx)
	cancel()
	if err != nil {
		slog.Error("notifier: failed to load notifications", "error", err)
		return
	}

	var targets []models.Notification
	for _, notif := range notifications {
		if notif.Enabled && n.matchesEvent(&notif, eventType) {
			targets = append(targets, notif)
		}
	}
	if len(targets) == 0 {
		return
	}
	out := normalizeEventPayload(eventType, payload)
	if n.outbox != nil {
		n.enqueue(ctx, targets, eventType, out)
		return
	}
	for _, notif := range targets {
		if err := n.send(ctx, &notif, out); err != nil {
			slog.Error("notifier: failed to send notification",
				"id", notif.ID,
				"name", notif.Name,
				"event", eventType,
				"error", err)
		}
	}
}

// Test sends a test payload to a single notification without persisting it.
func (n *Notifier) Test(ctx context.Context, notification *models.Notification) error {
	payload := normalizeEventPayload("test", map[string]interface{}{})
	return n.send(ctx, notification, payload)
}

// matchesEvent returns true if the notification is configured to fire for eventType.
func (n *Notifier) matchesEvent(notif *models.Notification, eventType string) bool {
	switch eventType {
	case EventGrabbed:
		return notif.OnGrab
	case EventBookImported:
		return notif.OnImport
	case EventDownloadFailed:
		return notif.OnFailure
	case EventHealth:
		return notif.OnHealth
	case EventUpgrade:
		return notif.OnUpgrade
	case EventBookAnnounced:
		return notif.OnBookAnnounced
	case EventRequestCreated:
		return notif.OnRequestCreated
	}
	return false
}

// send performs the actual HTTP request for a single notification.
func (n *Notifier) send(ctx context.Context, notif *models.Notification, payload map[string]interface{}) error {
	if notif.URL == "" {
		return fmt.Errorf("%w: notification %d has no URL configured", errURLNotAllowed, notif.ID)
	}

	// Revalidate URL at send time. A bad URL should never have reached here
	// (handlers validate on create/update), but a persisted row could predate
	// the validator, and DNS can shift after a row was saved.
	if n.validate != nil {
		if err := n.validate(notif.URL); err != nil {
			return fmt.Errorf("%w: %w", errURLNotAllowed, redactWebhookValidation(err, notif.URL))
		}
	}

	// Apprise's REST API (apprise-api) requires a "body" field and rejects any
	// payload without one ("Payload lacks minimum requirements"). Enrich a copy
	// of the payload with Apprise-friendly "body"/"title" fields so those
	// endpoints work out of the box. This is purely additive: the original keys
	// (title, message, and event-specific fields) are preserved, so existing
	// ntfy / Home Assistant / Discord-proxy consumers are unaffected. We copy
	// rather than mutate because Send reuses one payload map across every
	// configured notification.
	out := make(map[string]interface{}, len(payload)+2)
	for k, v := range payload {
		out[k] = v
	}
	if _, ok := out["body"]; !ok {
		if msg, _ := out["message"].(string); msg != "" {
			out["body"] = msg
		} else if title, _ := out["title"].(string); title != "" {
			out["body"] = title
		}
	}
	if title, _ := out["title"].(string); title == "" {
		out["title"] = "Bindery"
	}

	// Apprise reserves top-level "format" for the body's markup and rejects the
	// whole request with HTTP 400 when it holds anything but text/html/markdown
	// — so our media format made every bookImported and upgrade notification
	// fail before it was ever dispatched (#1886).
	//
	// Stripped here rather than in normalizeEventPayload so the collision costs
	// only the target that has it. "format" is documented (docs/API.md) and
	// every ntfy / Home Assistant / Discord-proxy consumer receives it today;
	// removing it globally would break their templates to accommodate a third
	// party. The same value is always present as "mediaFormat", so an Apprise
	// user has a key to template on and everyone else keeps both.
	if isAppriseTarget(notif.URL) {
		delete(out, "format")
	}

	// When a topic is configured, publish to the ntfy server root with the topic
	// in the JSON body. ntfy only parses a JSON body at the root URL; POSTed to a
	// topic URL it treats the body as plain text and prints the JSON verbatim
	// (#1323). The host is unchanged, so the URL already passed validation above.
	target := notif.URL
	if topic := strings.TrimSpace(notif.Topic); topic != "" {
		out["topic"] = topic
		target = ntfyRootURL(notif.URL)
	}

	body, err := json.Marshal(out)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	method := strings.ToUpper(notif.Method)
	if method == "" {
		method = http.MethodPost
	}

	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", redactWebhookError(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", useragent.Get())

	// Parse and apply extra headers stored as a JSON object.
	if notif.Headers != "" && notif.Headers != "{}" {
		var extraHeaders map[string]string
		if err := json.Unmarshal([]byte(notif.Headers), &extraHeaders); err == nil {
			for k, v := range extraHeaders {
				req.Header.Set(k, v)
			}
		}
	}

	resp, err := n.http.Do(req)
	if err != nil {
		// The *url.Error prints the full target URL, and a Discord, Slack or
		// Telegram webhook URL is itself the credential. Send logs this error
		// and the test endpoint returns it, so scrub it here.
		return fmt.Errorf("send webhook: %w", redactWebhookError(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &statusError{code: resp.StatusCode}
	}
	return nil
}
