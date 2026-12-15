package peerpolicy

import (
	"fmt"
	"testing"
	"time"

	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestServingSharedPoolsStayBounded(t *testing.T) {
	for _, shape := range reactorShapes {
		if shape.payload == 0 {
			continue
		}
		for _, protected := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/protected_%t", shape.name, protected), func(t *testing.T) {
				cfg := DefaultConfig()
				holders := make([]string, 0, 3*peersPerPool)
				for i := range cap(holders) {
					holders = append(holders, fmt.Sprintf("%040x", 0xa000+i))
				}
				if protected {
					cfg.ProtectedIDs = []string{peerA}
				}
				g, now := testGovernor(t, cfg)
				for i, id := range holders {
					held := holdQueued(t, g, id, shape, uint64(i)*1000)
					require.Positive(t, held, "holder %d", i)
				}
				require.Zero(t, testutil.ToFloat64(g.events.WithLabelValues("local_capacity")))
				*now += windowWidth
				req := shape.req
				req.Height = 1 << 40
				l, ok := g.Admit(peerA, req)
				require.True(t, ok, "%d full allowances must leave %s serving available", len(holders), shape.name)
				queue(t, l, shape.payload)
				l.Finish(true)
			})
		}
	}
}

func queue(t *testing.T, l servebudget.Lease, size uint64) {
	t.Helper()
	require.True(t, l.Prepare(size))
	h, ok := l.(servebudget.HandoffLease)
	require.True(t, ok)
	h.HandedOff()
}

func holdQueued(t *testing.T, g *Governor, id string, shape servingShape, base uint64) int {
	t.Helper()
	held := 0
	for height := base + 1; height <= base+uint64(2*maxPeerInflight); height++ {
		req := shape.req
		req.Height = height
		l, ok := g.Admit(id, req)
		if !ok {
			continue
		}
		queue(t, l, shape.payload)
		held++
	}
	require.LessOrEqual(t, held, maxPeerInflight, "a peer's queue must stay within its own allowance")
	return held
}

func TestServingLedgerKeepsProtectedEntries(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProtectedIDs = []string{peerB}
	g, now := testGovernor(t, cfg)
	req := servebudget.Request{Family: servebudget.Catchup, Height: 1, MaxBytes: 400}
	queued := make([]servebudget.Lease, 0, maxPeers)
	for i := range maxPeers {
		*now += 5 * time.Millisecond
		l, ok := g.Admit(fmt.Sprintf("%040x", 0xc000+i), req)
		require.True(t, ok, "peer %d", i)
		queue(t, l, 400)
		queued = append(queued, l)
	}
	for cycle := range 5 {
		*now += time.Second
		serve(t, g, peerB, req, 400)
		*now += time.Second
		g.Admit(fmt.Sprintf("%040x", 0xe000+cycle), req)
		require.LessOrEqual(t, publicEntries(g), maxPeers, "cycle %d", cycle)
		require.LessOrEqual(t, len(g.peers), maxPeers+1, "cycle %d", cycle)
	}
	queued[0].Finish(true)
	queued[1].Finish(true)
	for range 2 {
		*now += time.Second
		if l, ok := g.Admit(peerA, req); ok {
			queue(t, l, 400)
			l.Finish(true)
		}
	}
	require.Contains(t, g.peers, peerA)
	require.LessOrEqual(t, publicEntries(g), maxPeers)
}

func publicEntries(g *Governor) int {
	n := 0
	for id := range g.peers {
		if !g.protected[id] {
			n++
		}
	}
	return n
}

func TestServingHistoryHoldsPendingEntries(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RequestsPerSecond = 1024
	cfg.ProtectedIDs = []string{peerB}
	g, now := testGovernor(t, cfg)
	families := []servebudget.Family{servebudget.Catchup, servebudget.Block}
	for i := range 1000 {
		for _, family := range families {
			for height := range uint64(maxPeerInflight) {
				for {
					*now += time.Millisecond
					l, ok := g.Admit(fmt.Sprintf("%040x", 0x10000+i), servebudget.Request{Family: family, Height: height + 1, MaxBytes: 400})
					if ok {
						queue(t, l, 400)
						break
					}
				}
			}
		}
	}
	*now += 2 * windowCount * windowWidth
	deadline := *now + windowCount*windowWidth
	for height := uint64(1 << 20); *now < deadline; height++ {
		*now += time.Millisecond
		id := fmt.Sprintf("%040x", 0x20000+int(height%24))
		if l, ok := g.Admit(id, servebudget.Request{Family: families[height%2], Height: height, MaxBytes: 400}); ok {
			queue(t, l, 400)
			l.Finish(true)
		}
	}
	require.Zero(t, testutil.ToFloat64(g.events.WithLabelValues("history_capacity")))
	serve(t, g, peerB, servebudget.Request{Family: servebudget.Catchup, Height: 1 << 40, MaxBytes: 400}, 400)
}

func TestServingPendingHistoryBudget(t *testing.T) {
	for _, tc := range []struct {
		protected int
		want      uint64
	}{
		{0, maxPeers * 2 * maxPeerInflight},
		{3, (maxPeers + 3) * 2 * maxPeerInflight},
	} {
		cfg := DefaultConfig()
		for i := range tc.protected {
			cfg.ProtectedIDs = append(cfg.ProtectedIDs, fmt.Sprintf("%040x", i+1))
		}
		require.Equal(t, tc.want, cfg.pendingHistory())
		g, _ := testGovernor(t, cfg)
		_, history := cfg.historyLimits()
		require.Equal(t, history+tc.want, g.historyLimit)
	}
}

func TestServingSlotHeldUntilHandoff(t *testing.T) {
	g, _ := testGovernor(t, DefaultConfig())
	inflight := func() uint64 {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.pools[0].inflight
	}
	var encoding []servebudget.Lease
	for peer := range 3 * peersPerPool {
		for height := 1; height <= maxPeerInflight; height++ {
			l, ok := g.Admit(fmt.Sprintf("%040x", 0xb000+peer), servebudget.Request{Family: servebudget.Block, Height: uint64(height), MaxBytes: 4096})
			if !ok {
				break
			}
			require.True(t, l.Prepare(1024))
			encoding = append(encoding, l)
		}
	}
	require.Equal(t, g.pools[0].inflightCap, inflight(), "payloads still being encoded must hold their shared slots")
	block := servebudget.Request{Family: servebudget.Block, Height: 1, MaxBytes: 4096}
	_, ok := g.Admit(peerA, block)
	require.False(t, ok)

	handedOff := encoding[0].(servebudget.HandoffLease)
	handedOff.HandedOff()
	handedOff.HandedOff()
	require.Equal(t, g.pools[0].inflightCap-1, inflight(), "a handoff releases its slot once")
	encoding[0].Finish(true)
	require.Equal(t, g.pools[0].inflightCap-1, inflight(), "finish after handoff must not release the slot again")

	encoding[1].Finish(false)
	encoding[1].(servebudget.HandoffLease).HandedOff()
	require.Equal(t, g.pools[0].inflightCap-2, inflight(), "finish before handoff releases the slot once")

	l, ok := g.Admit(peerA, block)
	require.True(t, ok, "released slots must admit new serving")
	l.Finish(false)
	for _, l := range encoding[2:] {
		l.Finish(true)
	}
	require.Zero(t, inflight())
}
