package models

import "time"

type Notification struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	URL     string `json:"url"`
	Method  string `json:"method"`
	Headers string `json:"headers"`
	// Topic, when set, makes the webhook POST to the server root with a "topic"
	// field instead of POSTing to URL directly. This is what ntfy needs to render
	// a JSON payload natively instead of printing it verbatim (#1323).
	Topic     string `json:"topic"`
	OnGrab    bool   `json:"onGrab"`
	OnImport  bool   `json:"onImport"`
	OnUpgrade bool   `json:"onUpgrade"`
	OnFailure bool   `json:"onFailure"`
	OnHealth  bool   `json:"onHealth"`
	// OnBookAnnounced fires when a refresh or scheduled discovery run adds
	// books to an author whose catalogue was already populated (#2236). Off
	// by default, like OnUpgrade and OnHealth.
	OnBookAnnounced bool      `json:"onBookAnnounced"`
	Enabled         bool      `json:"enabled"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`

	// OnRequestCreated fires when a requester asks for a book or an author
	// (migration 089). Off by default, like OnHealth.
	OnRequestCreated bool `json:"onRequestCreated"`
}

// Notification delivery states.
const (
	NotificationDeliveryPending   = "pending"
	NotificationDeliveryDelivered = "delivered"
	NotificationDeliveryFailed    = "failed"
)

// NotificationDelivery is one row of the webhook outbox and delivery log
// (#4059): one event for one target. It never carries the target's URL,
// headers or topic.
type NotificationDelivery struct {
	ID               int64  `json:"id"`
	NotificationID   int64  `json:"notificationId"`
	NotificationName string `json:"notificationName"`
	EventType        string `json:"eventType"`
	// Subject is the book, author or service the event was about.
	Subject string `json:"subject"`
	// Payload is the event body, set only while the row is pending. It is
	// never part of the API response.
	Payload  string `json:"-"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	// ErrorCode says why the last attempt failed (http_status, timeout, dns,
	// connection, url_not_allowed, redirect or request) or why the row was
	// given up unsent (expired, overflow or disabled). A tried row that expires
	// keeps its last failure. Empty on success.
	ErrorCode string `json:"errorCode"`
	// StatusCode is the HTTP status when ErrorCode is http_status.
	StatusCode    int        `json:"statusCode,omitempty"`
	NextAttemptAt *time.Time `json:"nextAttemptAt,omitempty"`
	CreatedAt     *time.Time `json:"createdAt,omitempty"`
	UpdatedAt     *time.Time `json:"updatedAt,omitempty"`
	DeliveredAt   *time.Time `json:"deliveredAt,omitempty"`
}
