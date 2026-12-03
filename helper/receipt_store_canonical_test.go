package helper

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"
)

func TestReceiptCandidateAdmission(t *testing.T) {
	h, blockHash := hashN(1), hashN(2)
	for _, tc := range []struct {
		name      string
		tx, block common.Hash
		number    *big.Int
		size      int
		keep      bool
	}{
		{"eligible", h, blockHash, big.NewInt(100), receiptStoreMaxKeptBytes, true},
		{"too large", h, blockHash, big.NewInt(100), receiptStoreMaxKeptBytes + 1, false},
		{"other transaction", hashN(3), blockHash, big.NewInt(100), 512, false},
		{"missing block hash", h, common.Hash{}, big.NewInt(100), 512, false},
		{"missing height", h, blockHash, nil, 512, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &ethTypes.Receipt{TxHash: tc.tx, BlockHash: tc.block, BlockNumber: tc.number}
			old := &receiptEntry{receipt: r, keptForVote: true, size: tc.size, state: stateDone}
			s := &receiptStore{entries: map[common.Hash]*receiptEntry{h: old}, bytes: tc.size, voteQ: make(chan queueItem, 1),
				canonicalHash: func(context.Context, *big.Int) (common.Hash, error) { return blockHash, nil }}
			e, handled := s.retryReceiptLocked(h, old, laneSpeculative)
			require.Equal(t, tc.keep, handled)
			if !tc.keep {
				require.Nil(t, e)
				require.Empty(t, s.entries)
				require.Zero(t, s.bytes)
				return
			}
			require.Same(t, old, e)
			s.voteQ <- queueItem{}
			e, handled = s.retryReceiptLocked(h, old, laneVote)
			require.True(t, handled)
			require.Nil(t, e)
			require.Same(t, old, s.entries[h])
			require.Equal(t, tc.size, s.bytes)
			<-s.voteQ
			e, handled = s.retryReceiptLocked(h, old, laneVote)
			require.True(t, handled)
			require.Same(t, r, e.candidate)
			require.Equal(t, tc.size, e.size)
			require.Equal(t, tc.size, s.bytes)
			s.newVote()
			require.True(t, s.demote(<-s.voteQ))
			require.Empty(t, s.entries)
			require.Zero(t, s.bytes)
		})
	}
}

func TestReceiptCanonicalLookupRequiresSuccessfulHeader(t *testing.T) {
	r := &ethTypes.Receipt{BlockHash: hashN(2), BlockNumber: big.NewInt(100)}
	s := &receiptStore{canonicalHash: func(_ context.Context, n *big.Int) (common.Hash, error) {
		require.Equal(t, r.BlockNumber, n)
		return r.BlockHash, errors.New("header unavailable")
	}}
	require.False(t, s.isCanonical(context.Background(), r))
}

func TestReceiptCanonicalLookupRequiresRequestedHeight(t *testing.T) {
	header, err := json.Marshal(&ethTypes.Header{Number: big.NewInt(99), Difficulty: big.NewInt(1)})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, header string
	}{
		{"unavailable", "null"},
		{"other height", string(header)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rpc := (&rpcStub{results: map[string]string{"eth_getBlockByNumber": tc.header}}).client(t)
			c := &ContractCaller{MainChainClient: ethclient.NewClient(rpc)}
			hash, err := c.l1CanonicalHash(context.Background(), big.NewInt(100))
			require.Error(t, err)
			require.Zero(t, hash)
		})
	}
}

func TestReceiptProofRefreshAndConsumption(t *testing.T) {
	block := hashN(88)
	tip := &ethTypes.Header{Number: big.NewInt(105)}
	read := func(context.Context) (*ethTypes.Header, error) { return tip, nil }
	r := &ethTypes.Receipt{BlockNumber: big.NewInt(100), BlockHash: block}
	s := &receiptStore{proofState: receiptProofState{head: read, voteHead: read}, entries: map[common.Hash]*receiptEntry{hashN(1): {candidate: r}}}
	var numbered atomic.Int32
	s.canonicalHash = func(context.Context, *big.Int) (common.Hash, error) { numbered.Add(1); return block, nil }
	ctx := context.Background()
	require.False(t, s.matchesProof(ctx, r))
	s.refreshProofs(ctx, tip)
	require.EqualValues(t, 1, numbered.Load())
	require.True(t, s.matchesProof(ctx, r))
	require.True(t, s.validateCandidate(ctx, r, 99, nil))
	require.True(t, s.validateCandidate(ctx, r, 0, errNoFinalized))
	require.EqualValues(t, 1, numbered.Load())
	// Finality promotion must perform its own numbered read, even at the exact finalized height.
	require.True(t, s.validateCandidate(ctx, r, 100, nil))
	require.EqualValues(t, 2, numbered.Load())
	s.refreshProofs(ctx, tip)
	require.EqualValues(t, 2, numbered.Load())
	original := tip
	tip = &ethTypes.Header{Number: big.NewInt(105), Time: 2}
	require.False(t, s.matchesProof(ctx, r))
	s.refreshProofs(ctx, original)
	require.False(t, s.matchesProof(ctx, r))
	s.canonicalHash = func(context.Context, *big.Int) (common.Hash, error) { return block, errors.New("failed header") }
	s.refreshProofs(ctx, tip)
	require.False(t, s.matchesProof(ctx, r))
	s.canonicalHash = func(context.Context, *big.Int) (common.Hash, error) { return block, nil }
	s.refreshProofs(ctx, tip)
	require.True(t, s.matchesProof(ctx, r))
	s.proofState.at = time.Now().Add(-2 * voteFreshness)
	require.False(t, s.matchesProof(ctx, r))
	for _, bad := range []*ethTypes.Receipt{{BlockHash: block}, {BlockNumber: big.NewInt(100)}, {BlockNumber: big.NewInt(100), BlockHash: hashN(99)}} {
		require.False(t, s.matchesProof(ctx, bad))
	}
}

func TestReceiptProofBoundedRotation(t *testing.T) {
	s := &receiptStore{proofHorizon: 4 * time.Hour, entries: make(map[common.Hash]*receiptEntry)}
	for i := range 12 {
		s.entries[hashN(i)] = &receiptEntry{keptForVote: true, storedAt: time.Now(), receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(int64(i)), BlockHash: hashN(i)}}
	}
	s.entries[hashN(20)] = &receiptEntry{candidate: &ethTypes.Receipt{BlockNumber: big.NewInt(20)}}
	s.entries[hashN(21)] = &receiptEntry{candidate: &ethTypes.Receipt{BlockNumber: big.NewInt(-1), BlockHash: hashN(21)}}
	s.entries[hashN(22)] = &receiptEntry{keptForVote: true, storedAt: time.Now().Add(-48 * time.Hour), receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(22), BlockHash: hashN(22)}}
	p := &s.proofState
	tip := hashN(50)
	require.Equal(t, []uint64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}, s.proofHeights())
	require.Equal(t, []uint64{0, 1, 2, 3, 4, 5, 6, 7}, p.pending(tip, s.proofHeights()))
	p.hashes[1] = hashN(1)
	p.hashes[99] = hashN(99)
	require.Equal(t, []uint64{8, 9, 10, 11, 0, 2, 3, 4}, p.pending(tip, s.proofHeights()))
	require.NotContains(t, p.hashes, uint64(99))
	require.Contains(t, p.hashes, uint64(1))
	require.NotEmpty(t, p.pending(hashN(51), s.proofHeights()))
	require.Empty(t, p.hashes)
}

func TestConfirmationsUseVoteHead(t *testing.T) {
	s := &receiptStore{latestOK: true, latestNum: 200, latestAt: time.Now(), finFailSince: time.Now().Add(-time.Hour), finErrAt: time.Now()}
	done, err := s.voteFinality(100, 6, true, &ethTypes.Header{Number: big.NewInt(105)})
	require.True(t, done)
	require.ErrorContains(t, err, "not enough confirmations")
	done, err = s.voteFinality(100, 6, true, &ethTypes.Header{Number: big.NewInt(106)})
	require.True(t, done)
	require.NoError(t, err)
}

func TestRevokedWaiterCannotReuseRecoveredFinality(t *testing.T) {
	h := hashN(8)
	e := &receiptEntry{final: true, state: stateDone, receipt: &ethTypes.Receipt{BlockNumber: big.NewInt(100)}}
	s := &receiptStore{finNum: 150, finOK: true, entries: map[common.Hash]*receiptEntry{h: e}}
	require.True(t, s.recheckFinal(h, e))
	s.revokeAbove(90)
	require.False(t, s.recheckFinal(h, e))
	r, final, err, ok := s.readyReceipt(h, e, true)
	require.True(t, ok)
	require.Nil(t, r)
	require.False(t, final)
	require.ErrorIs(t, err, errFinalityRevoked)
}

func TestReceiptProofHasPerLookupBudget(t *testing.T) {
	h := hashN(23)
	tip := &ethTypes.Header{Number: big.NewInt(110)}
	pause := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(60 * time.Millisecond):
			return nil
		}
	}
	read := func(ctx context.Context) (*ethTypes.Header, error) { return tip, pause(ctx) }
	s := &receiptStore{timeout: 120 * time.Millisecond, entries: map[common.Hash]*receiptEntry{h: {candidate: &ethTypes.Receipt{BlockNumber: big.NewInt(100), BlockHash: h}}},
		proofState: receiptProofState{head: read, voteHead: read}, fetchLatest: func(context.Context) (uint64, error) { return 110, nil },
		canonicalHash: func(ctx context.Context, _ *big.Int) (common.Hash, error) { return h, pause(ctx) }}
	s.refreshLatest(&finalizedRPCError{message: "finalized not supported"})
	require.Equal(t, h, s.proofState.hashes[100])
}

func TestReceiptProofRejectsChangesDuringLookup(t *testing.T) {
	tip := &ethTypes.Header{Number: big.NewInt(120)}
	r := &ethTypes.Receipt{BlockNumber: big.NewInt(100), BlockHash: hashN(100)}
	for _, mode := range []string{"missing head", "head error", "observed replacement", "replaced numbered block"} {
		t.Run(mode, func(t *testing.T) {
			s := &receiptStore{}
			p := &s.proofState
			p.tip, p.at, p.hashes = tip.Hash(), time.Now(), map[uint64]common.Hash{100: r.BlockHash}
			p.head = func(context.Context) (*ethTypes.Header, error) { return tip, nil }
			p.voteHead = func(context.Context) (*ethTypes.Header, error) {
				switch mode {
				case "missing head":
					return nil, nil
				case "head error":
					return tip, errors.New("unavailable")
				case "observed replacement":
					p.mu.Lock()
					p.tip = hashN(999)
					p.mu.Unlock()
				case "replaced numbered block":
					p.mu.Lock()
					delete(p.hashes, 100)
					p.mu.Unlock()
				}
				return tip, nil
			}
			require.False(t, s.matchesProof(context.Background(), r))
		})
	}
}

func TestReceiptProofRequiresMatchingClosingHead(t *testing.T) {
	tip := &ethTypes.Header{Number: big.NewInt(120)}
	for _, tc := range []struct {
		name string
		head *ethTypes.Header
		err  error
	}{
		{"reorg", &ethTypes.Header{Number: big.NewInt(120), Time: 1}, nil}, {"missing", nil, nil}, {"error", tip, errors.New("unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &ethTypes.Receipt{BlockNumber: big.NewInt(100), BlockHash: hashN(100)}
			s := &receiptStore{timeout: time.Second, entries: map[common.Hash]*receiptEntry{hashN(1): {candidate: r}},
				canonicalHash: func(context.Context, *big.Int) (common.Hash, error) { return r.BlockHash, nil }}
			s.proofState.head = func(context.Context) (*ethTypes.Header, error) { return tc.head, tc.err }
			s.refreshProofs(context.Background(), tip)
			require.Empty(t, s.proofState.hashes)
		})
	}
}
