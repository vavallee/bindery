package scheduler

import "context"

// WithNotificationDeliverer registers the webhook outbox job (#4059), every
// minute. New events are sent as they happen; this tick is what retries the
// failed ones and sends what a restart left queued.
func (s *Scheduler) WithNotificationDeliverer(d interface{ DeliverDue(context.Context) }) {
	s.addJob("@every 1m", "notification-deliver", func() {
		d.DeliverDue(s.ctx())
	})
}
