-- +migrate Up
-- notification_deliveries is the webhook outbox and its delivery log (#4059):
-- one row per event and target. A background worker sends pending rows and
-- retries the ones that fail.
--
-- No column holds the target's URL, headers or topic. The worker reads them
-- from notifications at send time, and a failure is recorded as a fixed code,
-- never as error text. payload is the event body, kept only while the row is
-- pending and blanked once it is delivered or given up on.
--
-- Time columns use the fixed width UTC shape of calibre_deliveries (see
-- migration 095), so they compare and sort as text.
CREATE TABLE IF NOT EXISTS notification_deliveries (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    notification_id INTEGER NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    event_type      TEXT    NOT NULL,
    subject         TEXT    NOT NULL DEFAULT '',
    payload         TEXT    NOT NULL DEFAULT '',
    state           TEXT    NOT NULL DEFAULT 'pending'
                    CHECK(state IN ('pending','delivered','failed')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    error_code      TEXT    NOT NULL DEFAULT '',
    status_code     INTEGER NOT NULL DEFAULT 0,
    next_attempt_at DATETIME NOT NULL,
    created_at      DATETIME NOT NULL,
    updated_at      DATETIME NOT NULL,
    delivered_at    DATETIME
);
CREATE INDEX IF NOT EXISTS idx_notification_deliveries_due
    ON notification_deliveries(state, notification_id, next_attempt_at);

-- +migrate Down
DROP TABLE IF EXISTS notification_deliveries;
