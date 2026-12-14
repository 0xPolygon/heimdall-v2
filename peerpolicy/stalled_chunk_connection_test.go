package peerpolicy

import (
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cometbft/cometbft/p2p/conn"
	"github.com/cometbft/cometbft/p2p/servebudget"
	"github.com/stretchr/testify/require"
)

const (
	chunkAdmissionBytes = 16e6
	chunkPayloadBytes   = 10e6
	stalledChunkPeers   = 14
)

func servingConnection(t *testing.T, cfg conn.MConnConfig, read func(net.Conn)) *conn.MConnection {
	t.Helper()
	local, remote := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		read(remote)
	}()
	t.Cleanup(func() {
		_ = remote.Close()
		<-done
	})
	writer := conn.NewMConnectionWithConfig(local, []*conn.ChannelDescriptor{{ID: 1, Priority: 1, SendQueueCapacity: 64}}, func(byte, []byte) {}, func(interface{}) {}, cfg)
	require.NoError(t, writer.Start())
	t.Cleanup(func() { _ = writer.Stop() })
	return writer
}

func stalledRead(c net.Conn) {
	_, _ = c.Read(make([]byte, 1))
}

func trickleRead(c net.Conn) {
	buf := make([]byte, 1024)
	for {
		if _, err := c.Read(buf); err != nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func drainRead(c net.Conn) {
	_, _ = io.Copy(io.Discard, c)
}

func TestServingStalledChunkConnectionsRecover(t *testing.T) {
	for _, tc := range []struct {
		name               string
		read               func(net.Conn)
		writeTimeout       time.Duration
		trackedSendTimeout time.Duration
	}{
		{"stalled_reader", stalledRead, 200 * time.Millisecond, time.Hour},
		{"trickle_reader", trickleRead, time.Hour, 200 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, now := testGovernor(t, DefaultConfig())
			cfg := conn.DefaultMConnConfig()
			cfg.SendRate, cfg.FlushThrottle = 1<<30, time.Millisecond
			cfg.WriteTimeout, cfg.TrackedSendTimeout = tc.writeTimeout, tc.trackedSendTimeout
			payload := make([]byte, chunkPayloadBytes)
			var completed, admitted atomic.Int64
			writers := make([]*conn.MConnection, 0, stalledChunkPeers)
			for peer := range stalledChunkPeers {
				writer := servingConnection(t, cfg, tc.read)
				if queueChunks(t, g, writer, fmt.Sprintf("%040x", 0xd000+peer), uint64(peer)*1000, payload, &admitted, &completed) > 0 {
					writers = append(writers, writer)
				}
			}
			require.Len(t, writers, stalledChunkPeers-1)
			*now += windowWidth
			_, ok := g.Admit(peerA, chunkRequest(1<<40))
			require.False(t, ok, "queued real-size chunks must fill state memory before the connections fail")

			require.Eventually(t, func() bool { return completed.Load() == admitted.Load() }, 30*time.Second, 10*time.Millisecond)
			for _, writer := range writers {
				require.Eventually(t, func() bool { return !writer.IsRunning() }, 5*time.Second, 10*time.Millisecond)
			}
			g.mu.Lock()
			stateMemory := g.pools[0].stateMemory
			g.mu.Unlock()
			require.Zero(t, stateMemory, "failed connections must release every queued chunk")

			*now += windowWidth
			honest := servingConnection(t, cfg, drainRead)
			lease, ok := g.Admit(peerA, chunkRequest(1<<40))
			require.True(t, ok, "public chunk serving must recover once the stalled connections fail")
			require.True(t, lease.Prepare(chunkPayloadBytes))
			written := make(chan bool, 1)
			require.True(t, honest.TrySendTracked(1, payload, func(ok bool) {
				lease.Finish(ok)
				written <- ok
			}))
			select {
			case ok := <-written:
				require.True(t, ok)
			case <-time.After(10 * time.Second):
				t.Fatal("public chunk did not flush to a reading peer")
			}
		})
	}
}

func chunkRequest(height uint64) servebudget.Request {
	return servebudget.Request{Family: servebudget.Chunk, Height: height, MaxBytes: chunkAdmissionBytes}
}

func queueChunks(t *testing.T, g *Governor, writer *conn.MConnection, id string, base uint64, payload []byte, admitted, completed *atomic.Int64) int {
	t.Helper()
	queued := 0
	for height := base + 1; height <= base+2*maxPeerInflight; height++ {
		lease, ok := g.Admit(id, chunkRequest(height))
		if !ok {
			continue
		}
		require.True(t, lease.Prepare(uint64(len(payload))))
		require.True(t, writer.TrySendTracked(1, payload, func(written bool) {
			lease.Finish(written)
			completed.Add(1)
		}))
		lease.(servebudget.HandoffLease).HandedOff()
		admitted.Add(1)
		queued++
	}
	return queued
}
