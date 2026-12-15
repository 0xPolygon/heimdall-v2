package helper

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
)

// receiptStoreSpecMaxResponseBytes bounds one speculative (mempool) receipt response before
// it is decoded. Honest side-tx receipts are a few KB; a larger one is left to the vote, which
// fetches it on the normal (unbounded) path.
const receiptStoreSpecMaxResponseBytes = 1 << 20

var errResponseTooLarge = errors.New("L1 response larger than the speculative limit")

// limitBodyTransport fails a response once its body passes max bytes, while it is read: the
// JSON decoder never sees more than max bytes.
type limitBodyTransport struct {
	base http.RoundTripper
	max  int64
}

func (t *limitBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength > t.max {
		_ = resp.Body.Close()
		return nil, errResponseTooLarge
	}
	resp.Body = &limitedBody{rc: resp.Body, left: t.max}
	return resp, nil
}

type limitedBody struct {
	rc   io.ReadCloser
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var one [1]byte
		if n, err := b.rc.Read(one[:]); n > 0 {
			return 0, errResponseTooLarge
		} else if err != nil {
			return 0, err
		}
		return 0, nil
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.rc.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.rc.Close() }

// newSpeculativeReceiptFetcher returns a receipt fetcher for speculative work whose responses
// are bounded by receiptStoreSpecMaxResponseBytes, or nil when the L1 endpoint is not http(s)
// (a websocket or IPC response cannot be bounded this way; speculative fetches are then off).
func newSpeculativeReceiptFetcher(url string) func(ctx context.Context, h common.Hash) (*ethTypes.Receipt, error) {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return nil
	}
	hc := &http.Client{Transport: &limitBodyTransport{base: http.DefaultTransport, max: receiptStoreSpecMaxResponseBytes}}
	rc, err := rpc.DialOptions(context.Background(), url, rpc.WithHTTPClient(hc))
	if err != nil {
		return nil
	}
	return ethclient.NewClient(rc).TransactionReceipt
}
