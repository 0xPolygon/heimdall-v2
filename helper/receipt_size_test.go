package helper

import (
	"context"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

// The speculative HTTP client stops reading a response past its byte limit, before any JSON
// decoding: a huge receipt chosen by a mempool tx costs at most the limit.
func TestLimitBodyTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := 512
		if r.URL.Path == "/big" {
			n = 4096
		}
		_, _ = w.Write([]byte(strings.Repeat("x", n)))
	}))
	defer srv.Close()
	c := &http.Client{Transport: &limitBodyTransport{base: http.DefaultTransport, max: 1024}}

	resp, err := c.Get(srv.URL + "/small")
	require.NoError(t, err)
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Len(t, b, 512)
	require.NoError(t, resp.Body.Close())

	resp, err = c.Get(srv.URL + "/big")
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	require.ErrorIs(t, err, errResponseTooLarge)
	require.NoError(t, resp.Body.Close())
}

// Only an endpoint whose responses can be bounded (http/https) gets speculative fetches.
func TestSpeculativeReceiptFetcherNeedsHTTP(t *testing.T) {
	for url, want := range map[string]bool{
		"http://127.0.0.1:8545":   true,
		"https://example.org/rpc": true,
		"ws://127.0.0.1:8546":     false,
		"/tmp/geth.ipc":           false,
		"":                        false,
	} {
		require.Equal(t, want, newSpeculativeReceiptFetcher(url) != nil, url)
	}
}

// Speculative fetches use their own (size-bounded) path; vote fetches, promoted hashes and
// hedges use the normal one.
func TestReceiptStore_SpeculativeFetchUsesItsOwnPath(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	var spec atomic.Int32
	s.fetchSpeculative = func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
		spec.Add(1)
		return &ethTypes.Receipt{TxHash: h, BlockNumber: big.NewInt(90)}, nil
	}

	e := s.request(hashN(35000), laneSpeculative)
	require.NotNil(t, e)
	<-e.done
	require.Equal(t, int32(1), spec.Load(), "speculative fetch on the bounded path")
	require.Equal(t, int32(0), l1.fetched.Load())

	_, _, err := waitFor(t, s, hashN(35001), time.Second)
	require.NoError(t, err)
	require.Equal(t, int32(1), spec.Load())
	require.Equal(t, int32(1), l1.fetched.Load(), "vote fetch on the normal path")
}

// A receipt too large for the speculative path is left to the vote, which fetches it itself.
func TestReceiptStore_OversizedSpeculativeReceiptLeftToVote(t *testing.T) {
	l1 := &fakeL1{finalized: 100, block: 90}
	s := l1.store(t)
	s.fetchSpeculative = func(context.Context, common.Hash) (*ethTypes.Receipt, error) {
		return nil, errResponseTooLarge
	}
	h := hashN(36000)
	e := s.request(h, laneSpeculative)
	require.NotNil(t, e)
	<-e.done
	require.True(t, errors.Is(e.err, errResponseTooLarge))
	require.Same(t, e, s.request(h, laneSpeculative), "no new speculative fetch for it (the failure is cached)")

	r, final, err := waitFor(t, s, h, time.Second)
	require.NoError(t, err)
	require.NotNil(t, r)
	require.True(t, final)
	require.Equal(t, int32(1), l1.fetched.Load(), "the vote fetched it on the normal path")
}
