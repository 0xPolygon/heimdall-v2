package peerpolicy

import (
	"strings"
	"sync"
	"time"

	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/prometheus/client_golang/prometheus"
)

const windowWidth = 10 * time.Second

type peerState struct {
	catchupBytes, catchupWork tokenBucket
	id                        string
	last                      time.Duration
	bytes, work               tokenBucket
	completed                 tokenBucket
	windows                   [windowCount]scoreWindow
	objects                   map[servebudget.Request]*object
	historyTick               int64
	// held mirrors the outstanding byte reservations of each allowance class,
	// so a shortfall a peer's own in-flight requests explain stays neutral.
	held                 [2]uint64
	memory               [2]uint64
	inflight, repeatHeld uint64

	catchupInflight, stateInflight uint64
	catchupTick                    int64
}

type Governor struct {
	mu          sync.Mutex
	cfg         Config
	now         func() time.Duration
	pools       [3]pool
	peers       map[string]*peerState
	protected   map[string]bool
	objects     uint64
	historyTick int64
	events      *prometheus.CounterVec
	windows     *prometheus.CounterVec
	risk        prometheus.Histogram

	objectLimit, historyLimit uint64
	catchupShare              fairShare
}

func New(cfg Config, registry prometheus.Registerer) (*Governor, error) {
	start := time.Now()
	return newGovernor(cfg, registry, func() time.Duration { return time.Since(start) })
}

func newGovernor(cfg Config, registry prometheus.Registerer, now func() time.Duration) (*Governor, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	g := &Governor{cfg: cfg, now: now, peers: make(map[string]*peerState), protected: make(map[string]bool)}
	g.objectLimit, g.historyLimit = cfg.historyLimits()
	g.historyLimit += cfg.pendingHistory()
	g.events = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "heimdall_peer_serving_events_total", Help: "Native serving admission and observational reputation events."}, []string{"reason"})
	g.windows = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "heimdall_peer_reputation_windows_total", Help: "Peer-specific excess intervals after three refusals."}, []string{"reason"})
	g.risk = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "heimdall_peer_reputation_risk", Help: "Event-sampled native peer risk in observation mode.", Buckets: []float64{0, 20, 25, 40, 50, 60, 80, 100}})
	if err := registry.Register(g); err != nil {
		return nil, err
	}
	for _, id := range cfg.ProtectedIDs {
		g.protected[strings.ToLower(id)] = true
	}
	// Disjoint shares prevent bulk peers from consuming catch-up or protected headroom.
	for i := range g.pools {
		g.pools[i] = newPool(cfg, 3, i == 1, now())
	}
	return g, nil
}

func (g *Governor) peer(id string, now time.Duration) *peerState {
	if len(id) != 40 {
		return nil
	}
	if p := g.peers[id]; p != nil {
		p.last = now
		return p
	}
	if len(g.peers) >= maxPeers && !g.makeRoom(id) {
		return nil
	}

	bulk := &g.pools[0]
	if g.protected[id] {
		bulk = &g.pools[2]
	}
	p := &peerState{id: id, last: now}
	p.bytes = newPeerBucket(g.cfg.PeerBytesPerSecond, g.cfg.PeerBurstBytes, bulk.bytes, now)
	p.work = newPeerBucket(g.cfg.PeerRequestsPerSecond, g.cfg.PeerRequestsPerSecond, bulk.familyWork[0], now)
	p.catchupBytes = newPeerBucket(g.cfg.PeerBytesPerSecond, g.cfg.PeerBurstBytes, g.pools[1].bytes, now)
	p.catchupWork = newPeerBucket(g.cfg.PeerRequestsPerSecond, g.cfg.PeerRequestsPerSecond, g.pools[1].familyWork[0], now)
	// Fair sharing can reduce serving capacity without exceeding the configured peer allowance.
	p.completed = newBucket(g.cfg.PeerBytesPerSecond, g.cfg.PeerBurstBytes, now)
	g.peers[id] = p
	return p
}

func (g *Governor) makeRoom(id string) bool {
	evicted := g.evictIdle()
	return g.protected[id] || evicted && len(g.peers) < maxPeers
}

func (g *Governor) Admit(id string, request servebudget.Request) (servebudget.Lease, bool) {
	return g.admit(id, request, true)
}

func (g *Governor) Retry(id string, request servebudget.Request) (servebudget.Lease, bool) {
	return g.admit(id, request, false)
}

func (g *Governor) admit(id string, request servebudget.Request, observe bool) (servebudget.Lease, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if request.MaxBytes == 0 || request.MaxBytes > g.cfg.MemoryBytes/2 || request.Family > servebudget.Catchup {
		return nil, false
	}
	now := g.now()
	p := g.peer(id, now)
	if p == nil {
		return nil, false
	}
	g.shareCatchup(p, request.Family, now)
	pool, ok := g.admissionPool(id, request, now)
	if !ok {
		return nil, false
	}
	defer func() {
		if observe && g.cfg.Observe {
			g.risk.Observe(float64(p.risk(int64(now / windowWidth))))
		}
	}()
	obj, estimate, repeat, ok := g.admitPeer(p, pool, request, now, observe)
	if !ok {
		return nil, false
	}
	return g.reserve(p, pool, obj, request, estimate, repeat, observe)
}

func (g *Governor) admissionPool(id string, request servebudget.Request, now time.Duration) (*pool, bool) {
	pool := &g.pools[g.poolIndex(id, request.Family)]
	memory := 2 * request.MaxBytes
	if !pool.hasCapacity(memory, request.Family, now) {
		g.events.WithLabelValues("local_capacity").Inc()
		return nil, false
	}
	if g.keepCatchupHeadroom(id, request.Family) && !pool.hasCatchupHeadroom(memory, now) {
		g.events.WithLabelValues("catchup_capacity").Inc()
		return nil, false
	}
	return pool, true
}

func (g *Governor) poolIndex(id string, family servebudget.Family) int {
	if family == servebudget.Catchup {
		return 1
	}
	if g.protected[id] {
		return 2
	}
	return 0
}

func (g *Governor) stateQueueFull(p *peerState, family servebudget.Family) bool {
	return stateFamily(family) && !g.protected[p.id] && p.stateInflight >= maxPublicStatePending
}

func (g *Governor) keepCatchupHeadroom(id string, family servebudget.Family) bool {
	return family == servebudget.Catchup && len(g.protected) > 0 && !g.protected[id]
}

func (g *Governor) catchupByteFloor(id string, family servebudget.Family) float64 {
	if g.keepCatchupHeadroom(id, family) {
		return g.pools[1].bytes.capacity / peersPerPool
	}
	return 0
}

func (g *Governor) refusal(w *scoreWindow, repeat bool, family servebudget.Family) {
	if family == servebudget.Catchup {
		g.events.WithLabelValues("catchup_capacity").Inc()
		return
	}
	name := "peer_allowance"
	count := &w.servingRefusals
	if repeat {
		name = "repeat_allowance"
		count = &w.repeatRefusals
	}
	g.events.WithLabelValues(name).Inc()
	if !g.cfg.Observe {
		return
	}
	previous := w.repeatRefusals + w.servingRefusals
	*count = min(*count+1, 3)
	if previous < 3 && w.repeatRefusals+w.servingRefusals >= 3 {
		if w.repeatRefusals > 0 && w.servingRefusals > 0 {
			name = "mixed_allowance"
		}
		g.windows.WithLabelValues(name).Inc()
	}
}

func (g *Governor) repeatRefusal(w *scoreWindow, family servebudget.Family, bytes uint64, observe bool) {
	if !observe {
		return
	}
	if bytes <= g.cfg.RepeatBytes-min(g.cfg.RepeatBytes, w.repeatedBytes) {
		g.events.WithLabelValues("repeat_reserved").Inc()
		return
	}
	g.refusal(w, true, family)
}

// Pending and failed sends consume capacity without proving completed serving.
func (g *Governor) byteRefusal(p *peerState, w *scoreWindow, family servebudget.Family, need uint64, now time.Duration, observe bool) {
	if !observe {
		return
	}
	if family != servebudget.Catchup {
		bytes, _, held := p.allowance(family)
		if float64(need) > bytes.capacity {
			g.events.WithLabelValues("peer_capacity").Inc()
			return
		}
		if bytes.available(now)+float64(*held) >= float64(need) {
			g.events.WithLabelValues("peer_reserved").Inc()
			return
		}
		if p.completed.available(now) >= float64(need) {
			g.events.WithLabelValues("peer_capacity").Inc()
			return
		}
	}
	g.refusal(w, false, family)
}

func (g *Governor) reserve(p *peerState, pool *pool, obj *object, req servebudget.Request, estimate uint64, repeat, observe bool) (servebudget.Lease, bool) {
	memory := 2 * req.MaxBytes
	poolBytes, familyWork := pool.allowance(req.Family)
	poolBytes.spend(estimate)
	peerBytes, peerWork, held := p.allowance(req.Family)
	peerBytes.spend(estimate)
	*held += estimate
	if repeat {
		p.repeatHeld += estimate
	}
	pool.work.spend(1)
	familyWork.spend(1)
	peerWork.spend(1)
	pool.memory += memory
	peerMemory := p.reservedMemory(req.Family)
	*peerMemory += memory
	pool.inflight++
	state := stateFamily(req.Family)
	if state {
		pool.stateMemory += memory
		pool.stateInflight++
	}
	p.inflight++
	if req.Family == servebudget.Catchup {
		p.catchupInflight++
	}
	if state {
		p.stateInflight++
	}
	obj.pending++
	g.events.WithLabelValues("admitted").Inc()
	return &lease{
		observe: observe,
		g:       g, p: p, pool: pool, obj: obj, memory: memory, bytes: estimate, repeat: repeat, state: state,
		byteFloor: g.catchupByteFloor(p.id, req.Family),
		peerBytes: peerBytes, poolBytes: poolBytes, held: held, peerMemory: peerMemory,
	}, true
}

func (g *Governor) admitPeer(p *peerState, pool *pool, req servebudget.Request, now time.Duration, observe bool) (*object, uint64, bool, bool) {
	tick := int64(now / windowWidth)
	obj := g.lookupObject(p, req, tick)
	if !g.peerHasRoom(p, pool, req, obj) {
		return nil, 0, false, false
	}
	// Unseen payloads need their full allowance before the store read and encoding.
	estimate := req.MaxBytes
	if obj != nil && obj.bytes > 0 {
		estimate = obj.bytes
	}
	poolBytes, _ := pool.allowance(req.Family)
	if poolBytes.available(now) < float64(estimate)+g.catchupByteFloor(p.id, req.Family) {
		g.events.WithLabelValues("local_bytes").Inc()
		return nil, 0, false, false
	}
	w := p.window(tick)
	repeat := obj != nil && obj.copies >= 2 && req.Family != servebudget.Catchup && req.Family != servebudget.Snapshot
	if repeat && estimate > g.cfg.RepeatBytes-min(g.cfg.RepeatBytes, w.repeatedBytes+p.repeatHeld) {
		g.repeatRefusal(w, req.Family, estimate, observe)
		return nil, 0, false, false
	}
	if !g.admitAllowance(p, w, req, estimate, now, observe) {
		return nil, 0, false, false
	}
	// History is recorded last so a refused request cannot claim a slot.
	if obj == nil {
		obj = g.newObject(p, req, tick)
	}
	return obj, estimate, repeat, obj != nil
}

func (g *Governor) peerHasRoom(p *peerState, pool *pool, req servebudget.Request, obj *object) bool {
	memoryCap, inflightCap := pool.memoryCap, pool.inflightCap
	if stateFamily(req.Family) {
		memoryCap, inflightCap = memoryCap/2, inflightCap/2
	}
	if *p.reservedMemory(req.Family)+2*req.MaxBytes > memoryCap/peersPerPool {
		g.events.WithLabelValues("peer_memory_capacity").Inc()
		return false
	}
	// Leave room for at least three peers in each pool. Comet admits every
	// catch-up vote of a height under one request, so a pending catch-up
	// object is the previous vote still flushing, not a duplicate send.
	busyObject := obj != nil && obj.pending > 0 && req.Family != servebudget.Catchup
	if p.pending(req.Family) >= min(maxPeerInflight, inflightCap/peersPerPool) || busyObject || g.stateQueueFull(p, req.Family) {
		g.events.WithLabelValues("peer_busy").Inc()
		return false
	}
	return true
}

// admitAllowance charges nothing; it reports whether the peer's own rate and
// byte allowances can fund estimate, recording why when they cannot.
func (g *Governor) admitAllowance(p *peerState, w *scoreWindow, req servebudget.Request, estimate uint64, now time.Duration, observe bool) bool {
	peerBytes, peerWork, _ := p.allowance(req.Family)
	if avail := peerBytes.available(now); avail < float64(estimate) {
		g.byteRefusal(p, w, req.Family, estimate, now, observe)
		return false
	}
	// Native sync has no negotiated request rate or retry-after signal.
	// Work backpressure alone cannot distinguish catch-up from abuse.
	if peerWork.available(now) < 1 {
		g.events.WithLabelValues("peer_work_capacity").Inc()
		return false
	}
	return true
}

func (g *Governor) evictIdle() bool {
	var oldest *peerState
	for _, p := range g.peers {
		if p.inflight == 0 && (oldest == nil || p.last < oldest.last) {
			oldest = p
		}
	}
	if oldest == nil {
		return false
	}
	delete(g.peers, oldest.id)
	g.forget(oldest)
	g.events.WithLabelValues("evicted").Inc()
	return true
}

func (p *peerState) allowance(family servebudget.Family) (*tokenBucket, *tokenBucket, *uint64) {
	if family == servebudget.Catchup {
		return &p.catchupBytes, &p.catchupWork, &p.held[1]
	}
	return &p.bytes, &p.work, &p.held[0]
}

func (p *peerState) pending(family servebudget.Family) uint64 {
	if family == servebudget.Catchup {
		return p.catchupInflight
	}
	return p.inflight - p.catchupInflight
}

func (p *peerState) reservedMemory(family servebudget.Family) *uint64 {
	if family == servebudget.Catchup {
		return &p.memory[1]
	}
	return &p.memory[0]
}
