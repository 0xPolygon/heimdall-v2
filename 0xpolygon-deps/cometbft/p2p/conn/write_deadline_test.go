package conn

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/fortytw2/leaktest"
	"github.com/stretchr/testify/require"

	"github.com/cometbft/cometbft/libs/log"
)

const testWriteTimeout = 50 * time.Millisecond

func writeDeadlineConfig(timeout time.Duration) MConnConfig {
	cfg := DefaultMConnConfig()
	cfg.WriteTimeout = timeout
	cfg.FlushThrottle = 10 * time.Millisecond
	return cfg
}

func startDeadlineConn(t *testing.T, c net.Conn, cfg MConnConfig) (*MConnection, chan interface{}) {
	t.Helper()
	failures := make(chan interface{}, 1)
	onError := func(r interface{}) {
		select {
		case failures <- r:
		default:
		}
	}
	chDescs := []*ChannelDescriptor{{ID: 0x01, Priority: 1, SendQueueCapacity: 4}}
	mconn := NewMConnectionWithConfig(c, chDescs, func(byte, []byte) {}, onError, cfg)
	mconn.SetLogger(log.TestingLogger())
	require.NoError(t, mconn.Start())
	t.Cleanup(func() { _ = mconn.Stop() })
	return mconn, failures
}

func drain(t *testing.T, c net.Conn) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, c)
	}()
	t.Cleanup(func() {
		_ = c.Close()
		<-done
	})
}

func requireReceipt(t *testing.T, completed <-chan bool, want bool) {
	t.Helper()
	select {
	case got := <-completed:
		require.Equal(t, want, got)
	case <-time.After(10 * time.Second):
		t.Fatal("receipt never completed")
	}
}

func TestMConnectionBlockedReaderFailsWithinWriteTimeout(t *testing.T) {
	for _, tc := range []struct {
		name  string
		size  int
		flush time.Duration
	}{
		{name: "timer flush", size: 256, flush: 10 * time.Millisecond},
		{name: "buffer triggered", size: 4 * minWriteBufferSize, flush: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
			server, client := net.Pipe()
			t.Cleanup(func() { _ = server.Close() })
			cfg := writeDeadlineConfig(testWriteTimeout)
			cfg.FlushThrottle, cfg.SendRate = tc.flush, 1<<30
			mconn, failures := startDeadlineConn(t, client, cfg)

			completed := make(chan bool, 4)
			require.True(t, mconn.TrySendTracked(0x01, make([]byte, tc.size), func(ok bool) { completed <- ok }))
			for range 2 {
				require.True(t, mconn.TrySendTracked(0x01, []byte("queued"), func(ok bool) { completed <- ok }))
			}
			select {
			case <-failures:
			case <-time.After(10 * time.Second):
				t.Fatal("unread socket never failed the connection")
			}
			for range 3 {
				requireReceipt(t, completed, false)
			}
			require.False(t, mconn.IsRunning())

			mconn.cancelReceipts()
			select {
			case <-completed:
				t.Fatal("duplicate completion")
			default:
			}
		})
	}
}

func TestMConnectionWriteDeadlineRefreshesPerWrite(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
	server, client := net.Pipe()
	drain(t, server)
	mconn, failures := startDeadlineConn(t, client, writeDeadlineConfig(testWriteTimeout))

	for range 3 {
		completed := make(chan bool, 1)
		require.True(t, mconn.TrySendTracked(0x01, []byte("payload"), func(ok bool) { completed <- ok }))
		requireReceipt(t, completed, true)
		time.Sleep(4 * testWriteTimeout)
	}
	require.True(t, mconn.IsRunning())
	select {
	case r := <-failures:
		t.Fatalf("idle connection failed: %v", r)
	default:
	}
}

func TestMConnectionRateLimitedTransferIsNotTimed(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 20*time.Second))
	server, client := net.Pipe()
	drain(t, server)
	cfg := writeDeadlineConfig(testWriteTimeout)
	cfg.SendRate = 20000
	mconn, failures := startDeadlineConn(t, client, cfg)

	started := time.Now()
	for range 8 {
		completed := make(chan bool, 1)
		require.True(t, mconn.TrySendTracked(0x01, make([]byte, 5<<10), func(ok bool) { completed <- ok }))
		requireReceipt(t, completed, true)
	}
	require.Greater(t, time.Since(started), testWriteTimeout, "transfer was not rate limited, so it proves nothing")
	require.True(t, mconn.IsRunning())
	select {
	case r := <-failures:
		t.Fatalf("rate limited transfer failed: %v", r)
	default:
	}
}

type undeadlinedConn struct {
	net.Conn
}

func (undeadlinedConn) SetWriteDeadline(time.Time) error {
	return errors.New("deadline unsupported")
}

func TestMConnectionDeadlineFailureIsTerminal(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
	server, client := net.Pipe()
	drain(t, server)
	mconn, failures := startDeadlineConn(t, undeadlinedConn{client}, writeDeadlineConfig(time.Hour))

	completed := make(chan bool, 1)
	require.True(t, mconn.TrySendTracked(0x01, []byte("payload"), func(ok bool) { completed <- ok }))
	select {
	case <-failures:
	case <-time.After(10 * time.Second):
		t.Fatal("unsupported deadline did not fail the connection")
	}
	requireReceipt(t, completed, false)
	require.False(t, mconn.IsRunning())
}

func TestMConnectionFlushStopBoundedByWriteTimeout(t *testing.T) {
	t.Cleanup(leaktest.CheckTimeout(t, 10*time.Second))
	server, client := net.Pipe()
	t.Cleanup(func() { _ = server.Close() })
	mconn, _ := startDeadlineConn(t, client, writeDeadlineConfig(testWriteTimeout))

	completed := make(chan bool, 4)
	for range 4 {
		require.True(t, mconn.TrySendTracked(0x01, make([]byte, 2<<10), func(ok bool) { completed <- ok }))
	}
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		mconn.FlushStop()
	}()
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("FlushStop parked on the unread socket")
	}
	for range 4 {
		requireReceipt(t, completed, false)
	}
}

func TestWriteTimeoutNormalizesToDefault(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		require.Equal(t, defaultWriteTimeout, newDeadlineWriter(nil, timeout).timeout)
	}
	require.Equal(t, time.Minute, newDeadlineWriter(nil, time.Minute).timeout)
	require.Equal(t, defaultWriteTimeout, DefaultMConnConfig().WriteTimeout)
}

func TestDeadlineWriterReportsDeadlineError(t *testing.T) {
	n, err := newDeadlineWriter(undeadlinedConn{}, time.Minute).Write([]byte("payload"))
	require.Zero(t, n)
	require.ErrorContains(t, err, "setting write deadline: deadline unsupported")
}
