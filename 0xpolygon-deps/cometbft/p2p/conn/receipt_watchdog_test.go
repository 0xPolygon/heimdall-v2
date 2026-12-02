package conn

import (
	"bytes"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/fortytw2/leaktest"
	"github.com/stretchr/testify/require"

	flow "github.com/cometbft/cometbft/libs/flowrate"
	"github.com/cometbft/cometbft/libs/log"
)

const testTrackedSendTimeout = 200 * time.Millisecond

func trickle(t *testing.T, c net.Conn) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1024)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		_ = c.Close()
		<-done
	})
}

func TestMConnectionTrackedSendTimeout(t *testing.T) {
	for _, tc := range []struct {
		name     string
		reader   func(*testing.T, net.Conn)
		size     int
		sendRate int64
		stops    bool
	}{
		{name: "stalled reader", reader: func(*testing.T, net.Conn) {}, size: 256, sendRate: 1 << 30, stops: true},
		{name: "trickle reader", reader: trickle, size: 8 << 20, sendRate: 1 << 30, stops: true},
		{name: "reading peer", reader: drain, size: 8 << 20, sendRate: 1 << 30, stops: false},
		{name: "self-throttled node", reader: drain, size: 100 << 10, sendRate: 100 << 10, stops: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
			server, client := net.Pipe()
			t.Cleanup(func() { _ = server.Close() })
			tc.reader(t, server)
			cfg := writeDeadlineConfig(time.Hour)
			cfg.SendRate, cfg.TrackedSendTimeout = tc.sendRate, testTrackedSendTimeout
			mconn, failures := startDeadlineConn(t, client, cfg)

			completed := make(chan bool, 1)
			require.True(t, mconn.TrySendTracked(0x01, make([]byte, tc.size), func(ok bool) { completed <- ok }))
			if !tc.stops {
				requireReceipt(t, completed, true)
				requireNoFailure(t, failures, 4*testTrackedSendTimeout)
				require.True(t, mconn.IsRunning())
				return
			}
			select {
			case r := <-failures:
				require.ErrorIs(t, r.(error), errTrackedSendTimeout)
			case <-time.After(10 * time.Second):
				t.Fatal("unflushed tracked send never stopped the connection")
			}
			requireReceipt(t, completed, false)
			require.False(t, mconn.IsRunning())
		})
	}
}

func TestMConnectionTrackedSendTimeoutIgnoresIdle(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	drain(t, server)
	cfg := writeDeadlineConfig(time.Hour)
	cfg.TrackedSendTimeout = testTrackedSendTimeout
	mconn, failures := startDeadlineConn(t, client, cfg)
	require.True(t, mconn.Send(0x01, []byte("untracked")))
	requireNoFailure(t, failures, 4*testTrackedSendTimeout)
	require.True(t, mconn.IsRunning())
}

func TestTrackedSendTimeoutNormalizesToDefault(t *testing.T) {
	for _, tc := range []struct {
		in, want time.Duration
	}{
		{0, defaultTrackedSendTimeout},
		{-time.Second, defaultTrackedSendTimeout},
		{time.Nanosecond, time.Nanosecond},
		{time.Minute, time.Minute},
	} {
		require.Equal(t, tc.want, trackedSendTimeout(tc.in))
	}
	require.Equal(t, defaultTrackedSendTimeout, DefaultMConnConfig().TrackedSendTimeout)
}

func TestReceiptCheckInterval(t *testing.T) {
	require.Equal(t, 30*time.Second, receiptCheckInterval(2*time.Minute))
	require.Equal(t, 50*time.Millisecond, receiptCheckInterval(testTrackedSendTimeout))
}

func TestTrackedSendAllowance(t *testing.T) {
	for _, tc := range []struct {
		name            string
		bytes, sendRate int64
		want            time.Duration
	}{
		{"unlimited send rate", 10 << 20, 0, time.Minute},
		{"negative send rate", 10 << 20, -1, time.Minute},
		{"nothing outstanding", 0, 5 << 20, time.Minute},
		{"mainnet send rate", 10 << 20, 5 << 20, time.Minute + 4*time.Second},
		{"low send rate", 208 << 20, 512 << 10, time.Minute + 832*time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, trackedSendAllowance(time.Minute, tc.bytes, tc.sendRate))
		})
	}
}

func TestMConnectionTrackedBacklogDrainsAtSendRate(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tracked []bool
		size    int
	}{
		{"tracked backlog", []bool{true, true, true, true}, 60 << 10},
		{"tracked ahead of untracked traffic", []bool{true, false, false, false}, 60 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(leaktest.CheckTimeout(t, 20*time.Second))
			server, client := net.Pipe()
			t.Cleanup(func() { _ = server.Close() })
			drain(t, server)
			cfg := writeDeadlineConfig(time.Hour)
			cfg.SendRate, cfg.TrackedSendTimeout = 100<<10, testTrackedSendTimeout
			mconn, failures := startDeadlineConn(t, client, cfg)

			completed := make(chan bool, len(tc.tracked))
			pending := 0
			started := time.Now()
			for i, tracked := range tc.tracked {
				size := tc.size
				if i == 0 {
					size = 4 << 10
				}
				if tracked {
					require.True(t, mconn.TrySendTracked(0x01, make([]byte, size), func(ok bool) { completed <- ok }))
					pending++
					continue
				}
				require.True(t, mconn.Send(0x01, make([]byte, size)))
			}
			for range pending {
				requireReceipt(t, completed, true)
			}
			require.Greater(t, time.Since(started), 4*testTrackedSendTimeout, "the backlog must take longer than the timeout to drain")
			requireNoFailure(t, failures, 2*testTrackedSendTimeout)
			require.True(t, mconn.IsRunning())
		})
	}
}

func TestReceiptExpired(t *testing.T) {
	c := &MConnection{sendMonitor: flow.New(0, 0), config: MConnConfig{SendRate: 1000}}
	now := time.Now()
	require.False(t, c.receiptExpired(now, time.Second))
	c.receipts = map[*sendReceipt]struct{}{
		{queued: now.Add(-time.Second)}: {},
	}
	require.False(t, c.receiptExpired(now, time.Second))
	c.receipts[&sendReceipt{queued: now.Add(-3 * time.Second)}] = struct{}{}
	require.True(t, c.receiptExpired(now, time.Second))
	c.sendMonitor.Update(1500)
	require.Eventually(t, func() bool { return c.sendMonitor.Status().Bytes == 1500 }, 5*time.Second, 10*time.Millisecond)
	require.False(t, c.receiptExpired(now, time.Second))
	c.receipts[&sendReceipt{queued: now.Add(-3 * time.Second), progress: 1000}] = struct{}{}
	require.True(t, c.receiptExpired(now, time.Second))
}

func requireNoFailure(t *testing.T, failures <-chan interface{}, wait time.Duration) {
	t.Helper()
	select {
	case r := <-failures:
		t.Fatalf("connection failed unexpectedly: %v", r)
	case <-time.After(wait):
	}
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestMConnectionTrackedSendTimeoutLogs(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	cfg := writeDeadlineConfig(time.Hour)
	cfg.SendRate, cfg.TrackedSendTimeout = 1<<30, testTrackedSendTimeout
	failures := make(chan interface{}, 1)
	mconn := NewMConnectionWithConfig(client, []*ChannelDescriptor{{ID: 0x01, Priority: 1, SendQueueCapacity: 4}}, func(byte, []byte) {}, func(r interface{}) {
		select {
		case failures <- r:
		default:
		}
	}, cfg)
	logs := &lockedBuffer{}
	mconn.SetLogger(log.NewTMLogger(logs))
	require.NoError(t, mconn.Start())
	t.Cleanup(func() { _ = mconn.Stop() })
	require.True(t, mconn.TrySendTracked(0x01, make([]byte, 256), func(bool) {}))
	select {
	case r := <-failures:
		require.ErrorIs(t, r.(error), errTrackedSendTimeout)
	case <-time.After(10 * time.Second):
		t.Fatal("unflushed tracked send never stopped the connection")
	}
	require.Contains(t, logs.String(), "Stopping connection with an unflushed tracked send")
}

func TestTrackedSendTimeoutReportedFirst(t *testing.T) {
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	failures := make(chan interface{}, 2)
	mconn, _ := startDeadlineConn(t, client, writeDeadlineConfig(time.Hour))
	mconn.onError = func(r interface{}) { failures <- r }
	mconn.stopForTrackedSendTimeout()
	mconn.stopForError(errors.New("closed pipe"))
	require.ErrorIs(t, (<-failures).(error), errTrackedSendTimeout)
	require.False(t, mconn.IsRunning())
	select {
	case r := <-failures:
		t.Fatalf("connection reported a second failure: %v", r)
	default:
	}
}
