package peerpolicy

import (
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cometbft/cometbft/blocksync"
	"github.com/cometbft/cometbft/p2p/conn"
	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/stretchr/testify/require"
)

func catchupConnection(t *testing.T, reading bool) *conn.MConnection {
	t.Helper()
	local, remote := net.Pipe()
	t.Cleanup(func() { require.NoError(t, remote.Close()) })
	if reading {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(io.Discard, remote)
		}()
		t.Cleanup(func() {
			require.NoError(t, remote.Close())
			<-done
		})
	}
	cfg := conn.DefaultMConnConfig()
	cfg.SendRate, cfg.FlushThrottle = 1<<30, time.Millisecond
	writer := conn.NewMConnectionWithConfig(local, []*conn.ChannelDescriptor{{ID: 1, Priority: 1, SendQueueCapacity: 64}}, func(byte, []byte) {}, func(interface{}) {}, cfg)
	require.NoError(t, writer.Start())
	t.Cleanup(func() {
		if err := writer.Stop(); err != nil && writer.IsRunning() {
			t.Error(err)
		}
	})
	return writer
}

const queuedCatchupPeers = 8

func TestServingCatchupConnectionRecovery(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ProtectedIDs = []string{peerB}
	g, _ := testGovernor(t, cfg)
	payload := make([]byte, 128<<10)
	req := servebudget.Request{Family: servebudget.Catchup, Height: 1, MaxBytes: blocksync.MaxMsgSize}
	var completed atomic.Int64
	admitted := int64(0)
	held := make([]*conn.MConnection, 0, queuedCatchupPeers)
	for peer := 1; peer <= queuedCatchupPeers; peer++ {
		writer, count := queueUnflushedCatchup(t, g, fmt.Sprintf("%040x", peer), req, payload, &completed)
		req.Height += 2 * maxPeerInflight
		held = append(held, writer)
		admitted += count
	}
	require.Equal(t, int64(queuedCatchupPeers*maxPeerInflight), admitted, "each peer fills only its own allowance")
	require.Zero(t, completed.Load(), "unflushed writes must still be outstanding")
	g.mu.Lock()
	inflight := g.pools[1].inflight
	g.mu.Unlock()
	require.Zero(t, inflight, "unflushed frames must not hold shared catch-up slots")
	serve(t, g, peerA, req, 100)
	assertProtectedCatchupFlushes(t, g, req)

	for _, writer := range held {
		require.NoError(t, writer.Stop())
	}
	require.Eventually(t, func() bool { return completed.Load() == admitted }, 5*time.Second, time.Millisecond)
	g.mu.Lock()
	memory := g.pools[1].memory
	g.mu.Unlock()
	require.Zero(t, memory, "disconnecting the peers must release every lease")
	serve(t, g, fmt.Sprintf("%040x", 1), req, 100)
}

func queueUnflushedCatchup(t *testing.T, g *Governor, id string, req servebudget.Request, payload []byte, completed *atomic.Int64) (*conn.MConnection, int64) {
	t.Helper()
	writer := catchupConnection(t, false)
	admitted := int64(0)
	for ; ; req.Height++ {
		lease, ok := g.Admit(id, req)
		if !ok {
			return writer, admitted
		}
		require.True(t, lease.Prepare(uint64(len(payload))))
		require.True(t, writer.TrySendTracked(1, payload, func(written bool) {
			lease.Finish(written)
			completed.Add(1)
		}))
		lease.(servebudget.HandoffLease).HandedOff()
		admitted++
	}
}

func assertProtectedCatchupFlushes(t *testing.T, g *Governor, req servebudget.Request) {
	t.Helper()
	writer := catchupConnection(t, true)
	lease, ok := g.Admit(peerB, req)
	require.True(t, ok)
	require.NotNil(t, lease)
	require.True(t, lease.Prepare(100))
	completed := make(chan bool, 1)
	require.True(t, writer.TrySendTracked(1, make([]byte, 100), func(written bool) {
		lease.Finish(written)
		completed <- written
	}))
	select {
	case written := <-completed:
		require.True(t, written)
	case <-time.After(time.Second):
		t.Fatal("protected catch-up did not flush while other writers were blocked")
	}
}
