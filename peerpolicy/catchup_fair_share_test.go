package peerpolicy

import (
	"fmt"
	"testing"
	"time"

	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/stretchr/testify/require"
)

func honestCatchupPerSecond(t *testing.T, readers int) ([]int, bool) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.ProtectedIDs = []string{peerB}
	g, now := testGovernor(t, cfg)
	var height uint64
	admit := func(id string) bool {
		height++
		l, ok := g.Admit(id, servebudget.Request{Family: servebudget.Catchup, Height: height, MaxBytes: 65536})
		if ok {
			queue(t, l, 65536)
			l.Finish(true)
		}
		return ok
	}
	honest := make([]int, 20)
	for attempt := range 200 {
		for range 20 {
			*now += 5 * time.Millisecond
			for r := range readers {
				for admit(fmt.Sprintf("%040x", 0xf000+r)) {
				}
			}
		}
		if admit(peerA) {
			honest[attempt/10]++
		}
	}
	return honest, admit(peerB)
}

func TestServingCatchupFairShare(t *testing.T) {
	for _, readers := range []int{1, 2, 3, 4, 8, 16} {
		t.Run(fmt.Sprintf("readers_%d", readers), func(t *testing.T) {
			honest, protected := honestCatchupPerSecond(t, readers)
			require.True(t, protected, "the protected peer keeps its reserved headroom")
			for second := 5; second < len(honest); second++ {
				require.Equal(t, 10, honest[second], "fast public readers must not starve another public peer's catch-up, second %d: %v", second, honest)
			}
		})
	}
}

func TestFairShareRoll(t *testing.T) {
	f := fairShare{tick: 4, active: 3, previous: 9}
	f.roll(4)
	require.Equal(t, fairShare{tick: 4, active: 3, previous: 9}, f)
	f.roll(5)
	require.Equal(t, fairShare{tick: 5, active: 0, previous: 3}, f)
	f.active = 2
	f.roll(7)
	require.Equal(t, fairShare{tick: 7, active: 0, previous: 0}, f)
}

func TestServingCatchupShareScope(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProtectedIDs = []string{peerB}
	g, now := testGovernor(t, cfg)
	*now = 10 * fairShareTick
	pool := g.pools[1]
	base := min(float64(cfg.PeerRequestsPerSecond), pool.familyWork[0].rate/peersPerPool)
	baseBytes := min(float64(cfg.PeerBytesPerSecond), pool.bytes.rate/peersPerPool)
	for _, id := range []string{peerA, peerB} {
		for _, family := range []servebudget.Family{servebudget.Catchup, servebudget.Block} {
			l, ok := g.Admit(id, servebudget.Request{Family: family, Height: 1, MaxBytes: 400})
			require.True(t, ok)
			l.Finish(true)
		}
	}
	a, b := g.peers[peerA], g.peers[peerB]
	require.Equal(t, fairShare{tick: 10, active: 1}, g.catchupShare, "only public catch-up counts toward the fair share")
	require.Equal(t, int64(10), a.catchupTick)
	require.Zero(t, b.catchupTick, "protected peers are not shared")
	require.Equal(t, base, a.catchupWork.rate, "a lone public peer keeps its full allowance")
	require.Equal(t, base, a.catchupWork.capacity)
	require.Equal(t, baseBytes, a.catchupBytes.rate)

	g.catchupShare.active = 8
	*now += time.Millisecond
	g.shareCatchup(a, servebudget.Catchup, *now)
	require.Equal(t, pool.familyWork[0].rate/8, a.catchupWork.rate, "contended catch-up work is shared equally")
	require.Equal(t, pool.familyWork[0].rate/8, a.catchupWork.capacity)
	require.LessOrEqual(t, a.catchupWork.tokens, a.catchupWork.capacity, "banked work is clamped to the share")
	require.Equal(t, pool.bytes.rate/8, a.catchupBytes.rate, "contended catch-up bytes are shared equally")
	g.shareCatchup(b, servebudget.Catchup, *now)
	g.shareCatchup(a, servebudget.Block, *now)
	require.Equal(t, base, b.catchupWork.rate)
	require.Equal(t, uint64(8), g.catchupShare.active)

	*now = 12 * fairShareTick
	g.shareCatchup(a, servebudget.Catchup, *now)
	require.Equal(t, fairShare{tick: 12, active: 1}, g.catchupShare)
	require.Equal(t, base, a.catchupWork.rate, "the share recovers once contention ends")
}

func TestServingCatchupShareSettlesAtPreviousRate(t *testing.T) {
	cfg := DefaultConfig()
	g, now := testGovernor(t, cfg)
	*now = 10 * fairShareTick
	l, ok := g.Admit(peerA, servebudget.Request{Family: servebudget.Catchup, Height: 1, MaxBytes: 400})
	require.True(t, ok)
	l.Finish(true)
	a := g.peers[peerA]
	g.catchupShare.active = 8
	g.shareCatchup(a, servebudget.Catchup, *now)
	shared, sharedBytes := a.catchupWork.rate, a.catchupBytes.rate
	a.catchupWork.tokens, a.catchupBytes.tokens = 0, 0

	*now += fairShareTick / 10
	g.catchupShare.active = 1
	g.shareCatchup(a, servebudget.Catchup, *now)
	require.Greater(t, a.catchupWork.rate, shared)
	require.InDelta(t, shared/10, a.catchupWork.tokens, 1e-9, "time spent shared refills at the shared rate")
	require.InDelta(t, sharedBytes/10, a.catchupBytes.tokens, 1, "time spent shared refills bytes at the shared rate")
}
