package helper

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/rpc"

	borgrpc "github.com/0xPolygon/heimdall-v2/x/bor/grpc"
)

// receiptStore returns the background receipt store, creating it on first use. It is nil when
// the caller has no main chain client or was not built by NewContractCaller.
func (c *ContractCaller) receiptStore() *receiptStore {
	if c.receiptsOnce == nil {
		return nil
	}
	c.receiptsOnce.Do(func() {
		if c.MainChainClient == nil {
			return
		}
		spec := newSpeculativeReceiptFetcher(c.MainChainURL)
		c.receipts = newReceiptStore(c.l1FinalizedNumber, c.MainChainClient.TransactionReceipt, c.MainChainTimeout,
			func(s *receiptStore) {
				s.fetchLatest = c.l1LatestNumber
				s.proofState.head = func(ctx context.Context) (*ethTypes.Header, error) { return c.MainChainClient.HeaderByNumber(ctx, nil) }
				s.proofState.voteHead = c.voteMainHead
				s.canonicalHash = c.l1CanonicalHash
				s.fetchSpeculative = spec
				s.specDisabled = spec == nil
				if c.voteCarry != nil {
					s.speculativeBudget = c.voteCarry.admission
				}
			})
	})
	return c.receipts
}

// l1FinalizedNumber reads the L1 finalized block number.
func (c *ContractCaller) l1FinalizedNumber(ctx context.Context) (uint64, error) {
	return headerNumber(c.MainChainClient.HeaderByNumber(ctx, big.NewInt(int64(rpc.FinalizedBlockNumber))))
}

func (c *ContractCaller) l1CanonicalHash(ctx context.Context, number *big.Int) (common.Hash, error) {
	h, hash, err := c.l1HeaderWithHash(ctx, number)
	if err != nil {
		return common.Hash{}, err
	}
	if h.Number == nil || h.Number.Cmp(number) != 0 {
		return common.Hash{}, errors.New("unexpected L1 header height")
	}
	return hash, nil
}

// l1HeaderWithHash returns the L1 header at number (latest when nil) and the hash L1 reports for it.
// Our header type can miss fields of newer L1 forks (e.g. Amsterdam), so Header.Hash() may not be the
// L1 block hash: use it only against other decoded headers, never in L1 calls or receipt checks.
func (c *ContractCaller) l1HeaderWithHash(ctx context.Context, number *big.Int) (*ethTypes.Header, common.Hash, error) {
	var raw json.RawMessage
	if err := c.MainChainClient.Client().CallContext(ctx, &raw, "eth_getBlockByNumber", borgrpc.ToBlockNumArg(number), false); err != nil {
		return nil, common.Hash{}, err
	}
	var h *ethTypes.Header
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, common.Hash{}, err
	}
	if h == nil {
		return nil, common.Hash{}, ethereum.NotFound
	}
	var reported struct {
		Hash common.Hash `json:"hash"`
	}
	if err := json.Unmarshal(raw, &reported); err != nil {
		return nil, common.Hash{}, err
	}
	if reported.Hash == (common.Hash{}) {
		return nil, common.Hash{}, errors.New("L1 header without hash")
	}
	return h, reported.Hash, nil
}

// l1LatestNumber reads the L1 latest block number.
func (c *ContractCaller) l1LatestNumber(ctx context.Context) (uint64, error) {
	return headerNumber(c.MainChainClient.HeaderByNumber(ctx, nil))
}

func headerNumber(h *ethTypes.Header, err error) (uint64, error) {
	if err != nil {
		return 0, err
	}
	if h == nil || h.Number == nil {
		return 0, errors.New("header has no number")
	}
	return h.Number.Uint64(), nil
}

// voteFinalityFromStore decides a vote's finality check for a receipt in block from the store's
// background numbers (see receiptStore.voteFinality); done is false outside a vote or when they
// are not fresh, and the caller then does its usual lookups.
func (c *ContractCaller) voteFinalityFromStore(ctx context.Context, block, required uint64, allowConfirmations bool, head *ethTypes.Header) (bool, error) {
	if !isVoteReceiptsCtx(ctx) {
		return false, nil
	}
	store := c.receiptStore() //nolint:contextcheck // the store and its refresher live for the node, not for this call's ctx
	if store == nil {
		return false, nil
	}
	return store.voteFinality(block, required, allowConfirmations, head)
}

// RequestVoteReceipts starts background fetches on the vote lane for the L1 tx hashes of the
// block being voted on, whose side-tx work ends at deadline, without waiting. It starts a new
// vote generation and schedules the hedges of hashes that joined speculative fetches in flight.
// It returns true only when every hash is stored or queued.
func (c *ContractCaller) RequestVoteReceipts(hashes []common.Hash, deadline time.Time) bool {
	if len(hashes) == 0 {
		return true // nothing to fetch: do not start the store (and its L1 polling) for it
	}
	store := c.receiptStore()
	if store == nil {
		return false
	}
	store.newVote()
	all := true
	for _, h := range hashes {
		if store.requestVote(h, deadline) == nil {
			all = false
		}
	}
	return all
}

// RequestSpeculativeReceipts starts background fetches on the speculative lane (mempool) for
// the given L1 tx hashes of side msgs signed by sender, charged to that sender's budget, without
// waiting. It returns true only when every hash is stored or queued.
func (c *ContractCaller) RequestSpeculativeReceipts(hashes []common.Hash, sender string) bool {
	store := c.receiptStore()
	if store == nil {
		return false
	}
	all := true
	for _, h := range hashes {
		if store.requestSpeculative(h, sender) == nil {
			all = false
		}
	}
	return all
}

// waitStoredReceipt reads tx from the background store; ok is false when there is no store or
// it could not take the request, and the caller then fetches directly.
func (c *ContractCaller) waitStoredReceipt(ctx context.Context, tx common.Hash) (*ethTypes.Receipt, bool, error, bool) {
	store := c.receiptStore() //nolint:contextcheck // the store and its refresher live for the node, not for this call's ctx
	if store == nil {
		return nil, false, nil, false
	}
	receipt, final, err, ok := store.wait(ctx, tx)
	if !ok {
		return nil, false, nil, false
	}
	if err != nil {
		if ctx.Err() != nil {
			// The vote window closed first; the fetch goes on in the background.
			Logger.Debug("Receipt not ready when the vote window closed", "txHash", tx.Hex())
		} else {
			Logger.Error("Error while fetching receipt from ethereum", "txHash", tx.Hex(), "error", err)
		}
		return nil, false, err, true
	}
	return receipt, final, nil, true
}

// WarmReceiptStore creates the background receipt store (and starts its finalized-number
// refresher) ahead of the first vote. It returns false when the store is not available.
func (c *ContractCaller) WarmReceiptStore() bool {
	return c.receiptStore() != nil
}

// CloseVoteReads stops node-owned background work. Closing an unused caller leaves it cold.
func (c *ContractCaller) CloseVoteReads() {
	if vc := c.voteCarry; vc != nil {
		vc.mu.Lock()
		vc.cancel()
		for k, stop := range vc.retries {
			delete(vc.retries, k)
			close(stop)
		}
		vc.mu.Unlock()
		vc.workers.Wait()
	}
	if c.receiptsOnce != nil {
		c.receiptsOnce.Do(func() {})
		if c.receipts != nil {
			c.receipts.close()
		}
	}
}

// close cancels outstanding RPCs and releases queued waiters before joining the workers.
func (s *receiptStore) close() {
	s.shutdown.Do(func() {
		s.mu.Lock()
		s.cancel()
		close(s.quit)
		for h, e := range s.entries {
			if e.state == stateQueued {
				e.state, e.err = stateDone, context.Canceled
				close(e.done)
				s.removeLocked(h, e)
			}
		}
		s.mu.Unlock()
		s.workers.Wait()
	})
}

func (s *receiptStore) rpcContext() context.Context {
	if s.lifetime != nil {
		return s.lifetime
	}
	return context.Background()
}
