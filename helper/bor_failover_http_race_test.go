package helper

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"cosmossdk.io/log"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/x/bor/failover"
	borgrpc "github.com/0xPolygon/heimdall-v2/x/bor/grpc"
)

// closeCountingGRPCClient embeds borgrpc.Client so it satisfies the interface
// without implementing every method; only Close is exercised here.
type closeCountingGRPCClient struct {
	borgrpc.Client
	closes atomic.Int32
}

func (c *closeCountingGRPCClient) Close(log.Logger) { c.closes.Add(1) }

// TestCloseBorChainClients_ConcurrentIsRaceFree drives the two shutdown paths
// (bridge teardown and the start-command cleanup goroutine) that reach
// CloseBorChainClients on the same SIGTERM. The package-level client pointers
// are read and written there, so without synchronization this trips -race.
func TestCloseBorChainClients_ConcurrentIsRaceFree(t *testing.T) {
	fake := &closeCountingGRPCClient{}
	borGRPCClient = fake
	t.Cleanup(func() { borGRPCClient = nil })

	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			CloseBorChainClients()
		}()
	}
	wg.Wait()

	require.Nil(t, borGRPCClient)
	require.Equal(t, int32(1), fake.closes.Load(), "set-to-nil under the lock must make the second call a no-op")
}

func TestBorHTTPFailover_SkipsCandidateDemotedBeforePromotion(t *testing.T) {
	tr := &borHTTPFailoverTransport{
		endpoints: []httpEndpoint{
			mustEndpointURL(t, "https://primary.example"),
			mustEndpointURL(t, "https://fallback.example"),
		},
		attemptTimeout: time.Second,
	}
	tr.base = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "fallback.example" {
			tr.health.Reclaim(0) // prober reclaimed while the fallback attempt was in flight
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":"0x1"}`)),
				Request:    r,
			}, nil
		}
		return nil, errors.New("primary down")
	})
	tr.health = failover.New(2, tr.probe, failover.Metrics{}, log.NewNopLogger())
	tr.health.SetTuning(5*time.Millisecond, 1, 0, 50*time.Millisecond)
	tr.health.MarkSuccess(1)

	resp, err := tr.RoundTrip(jsonRPCPost(t, "https://primary.example", dummyReq))
	require.Error(t, err)
	require.Nil(t, resp)
	require.Equal(t, 0, tr.health.Active())
	require.Empty(t, tr.health.Candidates(0))
}

func TestBorHTTPFailover_ShortDeadlineFailsOverOffHungPrimary(t *testing.T) {
	for _, hungBody := range []bool{false, true} {
		for _, budget := range []time.Duration{800 * time.Millisecond, 400 * time.Millisecond} {
			synctest.Test(t, func(t *testing.T) {
				tr := newTestTransport(
					mustEndpointURL(t, "https://primary.example"),
					mustEndpointURL(t, "https://fallback.example"),
				)
				tr.health.SetTuning(time.Second, 1, time.Minute, time.Second)
				tr.health.MarkSuccess(1)
				primaryHits := 0
				tr.base = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: r}
					resp.Body = io.NopCloser(strings.NewReader("answer"))
					if r.URL.Host == "fallback.example" {
						return resp, nil
					}
					primaryHits++
					if !hungBody {
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					body, w := io.Pipe()
					context.AfterFunc(r.Context(), func() { w.CloseWithError(r.Context().Err()) })
					resp.Body = body
					return resp, nil
				})
				call := func() (string, error) {
					ctx, cancel := context.WithTimeout(failover.WithOwnDeadline(t.Context()), budget)
					defer cancel()
					resp, err := tr.RoundTrip(jsonRPCPost(t, "https://primary.example", dummyReq).WithContext(ctx))
					if err != nil {
						return "", err
					}
					defer resp.Body.Close()
					body, err := io.ReadAll(resp.Body)
					return string(body), err
				}

				_, err := call()
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Equal(t, 0, tr.health.Active())

				start := time.Now()
				for range 3 {
					body, err := call()
					require.NoError(t, err)
					require.Equal(t, "answer", body)
				}
				require.Equal(t, budget/2, time.Since(start)) // only the first of the three waits
				require.Equal(t, 1, tr.health.Active())
				require.Equal(t, 2, primaryHits)
			})
		}
	}
}
