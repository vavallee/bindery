package bnf

import (
	"context"
	"time"

	"github.com/vavallee/bindery/internal/metadata"
)

// nameLookupReserve is how long before the caller's deadline linkUnlinked
// stops looking names up, leaving time to hand back the page it already has.
// A variable so tests can widen it.
var nameLookupReserve = time.Second

// nameLookupContext bounds the authority lookups of one page so that they end
// before the caller gives up: a slow lookup then leaves an author unlinked
// instead of losing the whole page (#4441). The deadline is read through
// metadata.SchedulingDeadline because a fetch shared by several callers
// carries none of its own. With no deadline to beat, only the client's
// timeout per request applies.
func nameLookupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, bounded := metadata.SchedulingDeadline(ctx)
	if !bounded {
		return ctx, func() {}
	}
	return context.WithDeadline(ctx, deadline.Add(-nameLookupReserve))
}
