package peerpolicy

import (
	"fmt"
	"testing"
	"time"

	"github.com/cometbft/cometbft/blocksync"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/stretchr/testify/require"
)

func TestServingCatchupProtectedHeadroom(t *testing.T) {
	for _, resource := range []string{"inflight", "memory", "bytes", "work"} {
		t.Run(resource, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.ProtectedIDs = []string{peerB}
			switch resource {
			case "inflight":
				cfg.MaxInflight = 36
			case "memory":
				cfg.MemoryBytes = 3600
			case "bytes":
				cfg.BurstBytes = 3600
			case "work":
				cfg.RequestsPerSecond, cfg.MaxInflight = 24, 24
			}
			g, _ := testGovernor(t, cfg)
			req := servebudget.Request{Family: servebudget.Catchup, Height: 1, MaxBytes: 100}
			admitted := 0
			for ; admitted < 100; admitted++ {
				lease, ok := g.Admit(fmt.Sprintf("%040x", admitted+1), req)
				if !ok {
					break
				}
				if resource != "inflight" {
					require.True(t, lease.Prepare(req.MaxBytes))
				}
				t.Cleanup(func() { lease.Finish(false) })
				if resource == "bytes" || resource == "work" {
					lease.Finish(true)
				}
			}
			require.Positive(t, admitted)
			require.Less(t, admitted, 100, "public catch-up must remain bounded")
			if resource != "bytes" {
				require.Equal(t, float64(1), testutil.ToFloat64(g.events.WithLabelValues("catchup_capacity")))
			}
			lease, ok := g.Admit(peerB, req)
			require.True(t, ok, "public %s saturation must leave protected catch-up capacity", resource)
			require.NotNil(t, lease, "protected catch-up must remain accounted")
			require.True(t, lease.Prepare(req.MaxBytes))
			lease.Finish(true)
		})
	}
}

func TestServingCatchupGrowthPreservesHeadroom(t *testing.T) {
	for _, tokens := range []float64{499, 500} {
		t.Run(fmt.Sprint(tokens), func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.BurstBytes = 3600
			cfg.ProtectedIDs = []string{peerB}
			g, _ := testGovernor(t, cfg)
			req := servebudget.Request{Family: servebudget.Catchup, Height: 1, MaxBytes: 100}
			serve(t, g, peerA, req, 1)
			g.pools[1].bytes.tokens = tokens
			lease, ok := g.Admit(peerA, req)
			require.True(t, ok)
			require.Equal(t, tokens == 500, lease.Prepare(100))
			lease.Finish(false)
			serve(t, g, peerB, req, 100)
		})
	}
}

func TestServingCatchupPublicCapacityBoundaries(t *testing.T) {
	for _, resource := range []string{"memory", "inflight", "work", "family_work", "bytes"} {
		for _, atLimit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%t", resource, atLimit), func(t *testing.T) {
				cfg := DefaultConfig()
				cfg.ProtectedIDs = []string{peerB}
				cfg.MemoryBytes, cfg.BurstBytes, cfg.MaxInflight = 3600, 3600, 36
				g, _ := testGovernor(t, cfg)
				setCatchupBoundary(&g.pools[1], resource, atLimit)
				req := servebudget.Request{Family: servebudget.Catchup, MaxBytes: 100}
				lease, ok := g.Admit(peerA, req)
				require.Equal(t, atLimit, ok)
				if ok {
					require.True(t, lease.Prepare(100))
					t.Cleanup(func() { lease.Finish(false) })
				}
				serve(t, g, peerB, req, 100)
			})
		}
	}
}

func setCatchupBoundary(p *pool, resource string, atLimit bool) {
	over := uint64(0)
	if !atLimit {
		over = 1
	}
	switch resource {
	case "memory":
		p.memory = 600 + over
	case "inflight":
		p.inflight = 7 + over
	case "work":
		p.work.tokens = 1 + p.work.capacity/peersPerPool - float64(over)
	case "family_work":
		p.familyWork[0].tokens = 1 + p.familyWork[0].capacity/peersPerPool - float64(over)
	case "bytes":
		p.bytes.tokens = 500 - float64(over)
	}
}

func TestServingCatchupProtectedWorkBurst(t *testing.T) {
	for _, tc := range []struct {
		rate, inflight uint64
	}{{8, 24}, {24, 24}, {2048, 240}} {
		t.Run(fmt.Sprint(tc.rate), func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.RequestsPerSecond, cfg.MaxInflight = tc.rate, tc.inflight
			cfg.ProtectedIDs = []string{peerB}
			g, _ := testGovernor(t, cfg)
			req := servebudget.Request{Family: servebudget.Catchup, MaxBytes: 1}
			pool := &g.pools[1]
			for i := uint64(0); ; i++ {
				req.Height = i + 1
				lease, ok := g.Admit(fmt.Sprintf("%040x", i+100), req)
				if !ok {
					break
				}
				require.True(t, lease.Prepare(1))
				lease.Finish(true)
			}
			require.GreaterOrEqual(t, pool.work.tokens, pool.work.capacity/peersPerPool)
			require.GreaterOrEqual(t, pool.familyWork[0].tokens, pool.familyWork[0].capacity/peersPerPool)
			burst := min(cfg.PeerRequestsPerSecond, uint64(pool.familyWork[0].capacity/peersPerPool))
			for i := uint64(0); i < burst; i++ {
				req.Height = i + 1
				serve(t, g, peerB, req, 1)
			}
		})
	}
}

func TestServingCatchupWorkFloorFractionalBoundary(t *testing.T) {
	for _, family := range []bool{false, true} {
		for _, delta := range []float64{-0.001, 0, 0.001} {
			t.Run(fmt.Sprintf("family=%t/delta=%g", family, delta), func(t *testing.T) {
				cfg := DefaultConfig()
				cfg.ProtectedIDs = []string{peerB}
				g, _ := testGovernor(t, cfg)
				p := &g.pools[1]
				bucket := &p.work
				if family {
					bucket = &p.familyWork[0]
				}
				bucket.tokens = 1 + bucket.capacity/peersPerPool + delta
				req := servebudget.Request{Family: servebudget.Catchup, MaxBytes: 1}
				lease, ok := g.Admit(peerA, req)
				require.Equal(t, delta >= 0, ok)
				if ok {
					lease.Finish(false)
				}
				serve(t, g, peerB, req, 1)
			})
		}
	}
}

func TestServingCatchupWorkWithoutProtectedPeers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RequestsPerSecond, cfg.MaxInflight = 8, 24
	g, _ := testGovernor(t, cfg)
	req := servebudget.Request{Family: servebudget.Catchup, MaxBytes: 1}
	for i := uint64(0); i < uint64(g.pools[1].work.capacity); i++ {
		req.Height = i + 1
		serve(t, g, fmt.Sprintf("%040x", i+100), req, 1)
	}
	_, ok := g.Admit(peerA, req)
	require.False(t, ok)
}

func TestServingCatchupWithoutProtectedPeers(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BurstBytes = 3600
	g, _ := testGovernor(t, cfg)
	g.pools[1].bytes.tokens = 400
	serve(t, g, peerA, servebudget.Request{Family: servebudget.Catchup, MaxBytes: 400}, 400)
}

func TestServingCatchupPublicAndProtectedProgress(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProtectedIDs = []string{peerB}
	g, now := testGovernor(t, cfg)
	pending := make(map[string]servebudget.Lease)
	for i := uint64(0); i < 2000; i++ {
		*now += 5 * time.Millisecond
		req := servebudget.Request{Family: servebudget.Catchup, Height: i/100 + 1, Format: 1, MaxBytes: blocksync.MaxMsgSize}
		for _, id := range []string{peerA, peerB} {
			if previous := pending[id]; previous != nil {
				previous.Finish(true)
			}
			lease, ok := g.Admit(id, req)
			require.True(t, ok, "200 votes/s must fit each peer's existing allowance")
			require.True(t, lease.Prepare(400))
			pending[id] = lease
		}
	}
	for id, lease := range pending {
		lease.Finish(true)
		require.Zero(t, g.Snapshot(id).Risk)
	}
}
