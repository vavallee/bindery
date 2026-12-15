package main

import "time"

// The weekly post runs at this slot. It must match the cron line of
// .github/workflows/discord-posts.yml; a test reads the workflow and checks.
const (
	slotWeekday = time.Wednesday
	slotHour    = 15
	slotMinute  = 23
)

// windowStart is the start of the period the weekly post covers: the slot
// before the latest one that has passed. A run at the slot, or a few hours
// late, therefore covers the week between the last two slots. Counting a fixed
// seven days back from the clock would lose a fragment merged just after one
// run whenever the next run starts late, and a wider window would list the
// fragments of the last days twice. A run that starts late can still repeat
// fragments merged between the slot and its real start; none is ever lost.
func windowStart(now time.Time) time.Time {
	now = now.UTC()
	slot := time.Date(now.Year(), now.Month(), now.Day(), slotHour, slotMinute, 0, 0, time.UTC)
	slot = slot.AddDate(0, 0, -int((now.Weekday()-slotWeekday+7)%7))
	if slot.After(now) {
		slot = slot.AddDate(0, 0, -7)
	}
	return slot.AddDate(0, 0, -7)
}
