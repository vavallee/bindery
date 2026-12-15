package main

import "time"

// The weekly post runs at this slot. It must match the cron line of
// .github/workflows/discord-posts.yml; a test reads the workflow and checks.
const (
	slotWeekday = time.Wednesday
	slotHour    = 15
	slotMinute  = 23
)

// window is the period of fragment dates a run lists. A zero value means no
// limit on that side.
type window struct{ since, until time.Time }

// weekWindow is the period the weekly post covers: from the slot before the
// latest one that has passed, up to and including that latest slot. A fragment
// is therefore listed by exactly one scheduled run, even when GitHub starts a
// run hours late: one merged after the slot waits for the next run, and none
// can fall between two runs. A week whose run was skipped, failed or switched
// off is not made up later.
func weekWindow(now time.Time) window {
	now = now.UTC()
	slot := time.Date(now.Year(), now.Month(), now.Day(), slotHour, slotMinute, 0, 0, time.UTC)
	slot = slot.AddDate(0, 0, -int((now.Weekday()-slotWeekday+7)%7))
	if slot.After(now) {
		slot = slot.AddDate(0, 0, -7)
	}
	return window{since: slot.AddDate(0, 0, -7), until: slot}
}

// sinceSlot is the window of a run started by hand: the same start, but no
// upper bound, so it also lists what merged since the latest slot. Run for
// real, it can list a fragment that the next scheduled run lists again.
func sinceSlot(now time.Time) window {
	w := weekWindow(now)
	w.until = time.Time{}
	return w
}
