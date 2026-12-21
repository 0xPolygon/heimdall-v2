package helper

import (
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/0xPolygon/heimdall-v2/metrics"
)

// resultRefusedSender is the request result when the sender's budget refuses the request.
const resultRefusedSender = "refused_sender"

// tokenBucket refills at rate tokens per second up to burst.
type tokenBucket struct {
	rate, burst, tokens float64
	last                time.Time
}

func (b *tokenBucket) refill(now time.Time) {
	if d := now.Sub(b.last).Seconds(); d > 0 {
		b.tokens = min(b.burst, b.tokens+d*b.rate)
	}
	b.last = now
}

// Both receipt fetches and auxiliary RPCs use global and per-validator token buckets.
type speculativeBudget struct {
	mu                      sync.Mutex
	spec                    tokenBucket
	senders                 map[string]*tokenBucket
	senderRate, senderBurst float64
}

func newSpeculativeBudget(now time.Time) *speculativeBudget {
	return &speculativeBudget{
		spec:    tokenBucket{rate: receiptStoreSpecRate, burst: receiptStoreSpecQueue, tokens: receiptStoreSpecQueue, last: now},
		senders: make(map[string]*tokenBucket), senderRate: receiptStoreSenderRate, senderBurst: receiptStoreSenderBurst,
	}
}

// setSpecRate sets the global speculative token bucket (perSecond refill, burst size) and
// fills it.
func (s *receiptStore) setSpecRate(perSecond, burst float64) {
	s.speculativeBudget.mu.Lock()
	defer s.speculativeBudget.mu.Unlock()
	s.spec = tokenBucket{rate: perSecond, burst: burst, tokens: burst, last: s.now()}
}

// setSenderRate sets the per-sender speculative buckets (perSecond refill, burst size) and
// resets them.
func (s *receiptStore) setSenderRate(perSecond, burst float64) {
	s.speculativeBudget.mu.Lock()
	defer s.speculativeBudget.mu.Unlock()
	s.senderRate, s.senderBurst = perSecond, burst
	s.senders = make(map[string]*tokenBucket)
}

// admitSpeculativeLocked reports whether a new speculative fetch of h for sender may start now:
// h is not cooling down and both the global and the sender's bucket have a token. It returns
// the sender's bucket (nil for an empty sender, which only internal callers use) so the caller
// charges both only once the work is queued.
func (s *receiptStore) admitSpeculativeLocked(h common.Hash, sender string) (*tokenBucket, bool, string) {
	now := s.now()
	if until, ok := s.cooldown[h]; ok {
		if now.Before(until) {
			return nil, false, "cooldown"
		}
		delete(s.cooldown, h)
	}
	return s.admitTokensLocked(sender, now)
}

func (s *speculativeBudget) admitTokensLocked(sender string, now time.Time) (*tokenBucket, bool, string) {
	s.spec.refill(now)
	if s.spec.tokens < 1 {
		return nil, false, "refused_rate"
	}
	if sender == "" {
		return nil, true, ""
	}
	b := s.senderBucketLocked(sender, now)
	if b == nil {
		return nil, false, resultRefusedSender
	}
	b.refill(now)
	if b.tokens < 1 {
		return nil, false, resultRefusedSender
	}
	return b, true, ""
}

// senderBucketLocked returns sender's bucket, creating a full one for a new sender. The map
// holds at most receiptStoreMaxSenders buckets: idle senders (full buckets) are dropped to make
// room, and nil is returned when there is still none.
func (s *speculativeBudget) senderBucketLocked(sender string, now time.Time) *tokenBucket {
	if b := s.senders[sender]; b != nil {
		return b
	}
	if len(s.senders) >= receiptStoreMaxSenders {
		for k, old := range s.senders {
			if old.refill(now); old.tokens >= old.burst {
				delete(s.senders, k)
			}
		}
		if len(s.senders) >= receiptStoreMaxSenders {
			return nil
		}
	}
	b := &tokenBucket{rate: s.senderRate, burst: s.senderBurst, tokens: s.senderBurst, last: now}
	s.senders[sender] = b
	return b
}

// admitWithShareLocked admits a new speculative fetch of h for sender (see
// admitSpeculativeLocked) and keeps the sender inside its share of the entries: past it, the
// sender's own oldest finished entry is replaced. It records the refusal reason.
func (s *receiptStore) admitWithShareLocked(h common.Hash, sender string) (*tokenBucket, bool) {
	b, ok, why := s.admitSpeculativeLocked(h, sender)
	if !ok {
		metrics.RecordReceiptStoreRequest(laneSpeculative.String(), why)
		return nil, false
	}
	if sender == "" || s.senderEntries[sender] < s.senderMaxEntries {
		return b, true
	}
	if s.evictOldestLocked(func(e *receiptEntry) bool { return e.sender == sender }) {
		metrics.RecordReceiptStoreRequest(laneSpeculative.String(), "replaced_own")
	}
	if s.senderEntries[sender] >= s.senderMaxEntries {
		metrics.RecordReceiptStoreRequest(laneSpeculative.String(), "refused_sender_full")
		return nil, false
	}
	return b, true
}

// chargeLocked charges a queued speculative entry to the global and the sender's budget and
// counts it in the sender's share.
func (s *receiptStore) chargeLocked(e *receiptEntry, sender string, senderBucket *tokenBucket) {
	s.spec.tokens--
	if senderBucket != nil {
		senderBucket.tokens--
	}
	if sender != "" {
		e.sender = sender
		s.senderEntries[sender]++
	}
}

// coolDownLocked stops speculative requests from fetching h again for receiptStoreNegativeTTL.
func (s *receiptStore) coolDownLocked(h common.Hash) {
	now := s.now()
	if len(s.cooldown) >= receiptStoreMaxEntries {
		for k, until := range s.cooldown {
			if !now.Before(until) {
				delete(s.cooldown, k)
			}
		}
		if len(s.cooldown) >= receiptStoreMaxEntries {
			return
		}
	}
	s.cooldown[h] = now.Add(receiptStoreNegativeTTL)
}

// canonicalSender returns one key for every spelling of an address (case, 0x prefix), so a
// sender cannot get a second budget by writing its address another way.
func canonicalSender(sender string) string {
	if len(sender) >= 2 && sender[0] == '0' && (sender[1] == 'x' || sender[1] == 'X') {
		sender = sender[2:]
	}
	return strings.ToLower(sender)
}

// releaseSenderLocked stops counting e against its sender's share (it was removed, or a vote
// took it over).
func (s *receiptStore) releaseSenderLocked(e *receiptEntry) {
	if e.sender == "" {
		return
	}
	if s.senderEntries[e.sender]--; s.senderEntries[e.sender] <= 0 {
		delete(s.senderEntries, e.sender)
	}
	e.sender = ""
}

// evictOldestLocked removes the oldest finished entry that match accepts and reports whether it
// removed one. Entries still queued or in flight are kept (their waiters need them).
func (s *receiptStore) evictOldestLocked(match func(*receiptEntry) bool) bool {
	var oldH common.Hash
	var old *receiptEntry
	for h, e := range s.entries {
		if e.state == stateDone && match(e) && (old == nil || e.storedAt.Before(old.storedAt)) {
			oldH, old = h, e
		}
	}
	if old == nil {
		return false
	}
	s.removeLocked(oldH, old)
	return true
}

// AllowMempoolRead charges a contract or Bor prefetch to both CheckTx rate limits.
// Vote-triggered reads have their own reserved capacity.
func (c *ContractCaller) AllowMempoolRead(sender string) bool {
	if c.voteCarry == nil || c.voteCarry.ctx.Err() != nil {
		return false
	}
	s := c.voteCarry.admission
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok, _ := s.admitTokensLocked(canonicalSender(sender), time.Now())
	if ok {
		s.spec.tokens--
		if b != nil {
			b.tokens--
		}
	}
	return ok
}
