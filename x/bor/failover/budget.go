package failover

import (
	"context"
	"errors"
	"time"
)

// minShortBudget is the least caller time worth judging an endpoint by or
// sharing: a call that starts later in its caller's window can miss the deadline
// on a healthy endpoint.
const minShortBudget = 100 * time.Millisecond

type ownDeadlineKey struct{}

// WithOwnDeadline marks the deadline of ctx as one this node set for its own work.
// Only such a deadline can make an endpoint suspect or shorten an attempt: API
// clients choose the deadlines of their queries, and a client that asks for too
// little time must not move the node to another endpoint.
func WithOwnDeadline(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownDeadlineKey{}, true)
}

// Budget decides how long each attempt of one call may take. Normally that is
// the full attempt timeout. When a WithOwnDeadline deadline comes first, it
// would end the call on the active endpoint before any failover. So if that
// endpoint recently used up another caller's deadline and there is a healthy
// fallback, each attempt gets half of the remaining time and the last one gets
// all of it.
//
// An endpoint that is slow but answers within its callers' deadlines never
// becomes suspect, so its calls are not cut short.
type Budget struct {
	health         *Health
	active         int
	attemptTimeout time.Duration
	short          bool
	split          bool
}

// NewBudget plans a call that starts on the active endpoint.
func (h *Health) NewBudget(ctx context.Context, active int, attemptTimeout time.Duration) Budget {
	b := Budget{health: h, active: active, attemptTimeout: attemptTimeout}
	if deadline, ok := ctx.Deadline(); ok && ctx.Value(ownDeadlineKey{}) != nil {
		remaining := time.Until(deadline)
		b.short = remaining >= minShortBudget && remaining <= attemptTimeout
	}
	b.split = b.short && h.suspect(active) && len(h.Candidates(active)) > 0
	return b
}

// AttemptTimeout returns the time for the next attempt; last means that no other
// endpoint is left to try after it.
func (b Budget) AttemptTimeout(ctx context.Context, last bool) time.Duration {
	if deadline, ok := ctx.Deadline(); ok && b.split && !last {
		return time.Until(deadline) / 2
	}
	return b.attemptTimeout
}

// Short reports whether the caller's own deadline comes before the attempt timeout.
func (b Budget) Short() bool { return b.short }

// Finish records whether the call used up its caller's deadline; a cancelled
// call says nothing about the endpoint. If sharing the time did not help
// either, the endpoint gets the whole deadline again: it may be slow rather
// than hung, with no faster fallback.
func (b Budget) Finish(ctx context.Context) {
	if b.short && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		b.health.setSuspect(b.active, !b.split)
	}
}

func (h *Health) setSuspect(i int, suspect bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.health[i].suspectSince = time.Time{}
	if suspect {
		h.health[i].suspectSince = time.Now()
	}
}

// suspect reports whether endpoint i recently used up a caller's deadline. The
// time counts from the endpoint's recovery and is twice what the prober can take
// to move traffic back, so an endpoint that still hangs is suspect on its return.
func (h *Health) suspect(i int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	since := h.health[i].suspectSince
	if since.IsZero() {
		return false
	}
	if h.health[i].healthySince.After(since) {
		since = h.health[i].healthySince
	}
	return time.Since(since) < 2*(h.promotionCooldown+h.checkInterval)
}
