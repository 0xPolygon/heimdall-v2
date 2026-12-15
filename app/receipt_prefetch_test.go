package app

import (
	"context"
	"fmt"
	"math/big"
	"sync/atomic"

	"testing"
	"time"

	"cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"

	storetypes "cosmossdk.io/store/types"
	"github.com/cometbft/cometbft/crypto/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	checkpointTypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	clerkTypes "github.com/0xPolygon/heimdall-v2/x/clerk/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
	topupTypes "github.com/0xPolygon/heimdall-v2/x/topup/types"
)

func speculativeQueued() float64 {
	return testutil.ToFloat64(metrics.ReceiptStoreRequestsTotal.WithLabelValues("speculative", "queued"))
}

// The CheckTx prefetch runs only on a current validator, and for an event record only when its
// sender is a current validator: fake records from anyone else are never fetched early.
func TestReceiptPrefetch_OnlyValidatorNodesAndValidatorSenders(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)

	l1 := fakeL1WithHead(t, 2*time.Millisecond, 0, 200)
	t.Cleanup(l1.Close)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	l1rc, err := rpc.Dial(l1.URL)
	require.NoError(t, err)
	cc.MainChainRPCClient, cc.MainChainClient, cc.MainChainTimeout = l1rc, ethclient.NewClient(l1rc), 5*time.Second
	cc.MainChainURL = l1.URL
	app.caller = cc

	n := 0
	eventTx := func(from string) sdk.Tx {
		n++
		b := app.GetTxConfig().NewTxBuilder()
		require.NoError(t, b.SetMsgs(&clerkTypes.MsgEventRecord{
			From:   from,
			TxHash: common.BigToHash(new(big.Int).Lsh(big.NewInt(1), uint(n))).Hex(),
		}))
		return b.GetTx()
	}
	outsider := secp256k1.GenPrivKey().PubKey().Address().String()

	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })

	// Before Zurich the vote path never reads the store: no prefetch at all. The tx would be
	// voted on at the next height, so the gate is Zurich at ctx height + 1.
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{zurich: ctx.BlockHeight() + 2}.set(t)
	before := speculativeQueued()
	app.requestReceiptsForTx(ctx, eventTx(validators[1].Signer))
	require.Equal(t, before, speculativeQueued(), "no prefetch when Zurich starts after the next height")
	forkHeights{zurich: ctx.BlockHeight() + 1}.set(t)
	app.requestReceiptsForTx(ctx, eventTx(validators[1].Signer))
	require.Equal(t, before+1, speculativeQueued(), "prefetch when the next height is the Zurich height")
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)

	// Non-validator node: never prefetches.
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	before = speculativeQueued()
	app.requestReceiptsForTx(ctx, eventTx(validators[0].Signer))
	require.Equal(t, before, speculativeQueued(), "a non-validator node must not prefetch")

	// Validator node.
	helper.SetTestPrivPubKey(valKeys[0])
	before = speculativeQueued()
	app.requestReceiptsForTx(ctx, eventTx(outsider))
	require.Equal(t, before, speculativeQueued(), "an event record from a non-validator must not be prefetched")

	app.requestReceiptsForTx(ctx, eventTx(validators[1].Signer))
	require.Equal(t, before+1, speculativeQueued(), "an event record from a validator is prefetched")
}

// The decorator runs only in CheckTx (not ReCheckTx, simulate or block execution), and the
// validator lookups it triggers do not use the tx's gas.
func TestReceiptPrefetchDecorator_CheckTxOnlyAndNoGas(t *testing.T) {
	calls := 0
	var gasSeen storetypes.Gas
	d := receiptPrefetchDecorator{request: func(ctx sdk.Context, _ sdk.Tx) {
		calls++
		gasSeen = ctx.GasMeter().GasConsumed()
	}}
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, nil }
	base := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(1000))

	_, err := d.AnteHandle(base.WithIsCheckTx(false), nil, false, next)
	require.NoError(t, err)
	_, err = d.AnteHandle(base.WithIsCheckTx(true), nil, true, next)
	require.NoError(t, err)
	_, err = d.AnteHandle(base.WithIsReCheckTx(true), nil, false, next)
	require.NoError(t, err)
	require.Equal(t, 0, calls, "block execution, simulate and ReCheckTx must not prefetch")

	checkCtx := base.WithIsCheckTx(true)
	_, err = d.AnteHandle(checkCtx, nil, false, next)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Zero(t, gasSeen)
	require.Zero(t, checkCtx.GasMeter().GasConsumed(), "the decorator itself charges no gas")
}

// The gas meter guard in requestReceiptsForTx: its state reads must not be charged to the tx.
func TestReceiptPrefetch_ReadsDoNotChargeTxGas(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)

	l1 := fakeL1WithHead(t, 2*time.Millisecond, 0, 200)
	t.Cleanup(l1.Close)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	l1rc, err := rpc.Dial(l1.URL)
	require.NoError(t, err)
	cc.MainChainRPCClient, cc.MainChainClient, cc.MainChainTimeout = l1rc, ethclient.NewClient(l1rc), 5*time.Second
	cc.MainChainURL = l1.URL
	app.caller = cc

	before := speculativeQueued()
	b := app.GetTxConfig().NewTxBuilder()
	require.NoError(t, b.SetMsgs(&clerkTypes.MsgEventRecord{From: validators[1].Signer, TxHash: common.HexToHash("0xabc1").Hex()}))
	meter := storetypes.NewGasMeter(1_000_000)
	app.requestReceiptsForTx(ctx.WithGasMeter(meter), b.GetTx())
	require.Equal(t, before+1, speculativeQueued(), "the validator reads ran and the prefetch happened")
	require.Zero(t, meter.GasConsumed())
}

// Every side msg that carries an L1 tx hash is prefetched only when its signer (From, or
// Proposer for a topup) is a current validator. Honest ones come from the validators' own
// bridges; any other account could otherwise make every validator fetch attacker-chosen hashes
// from L1 before the tx is even in a block.
func TestReceiptPrefetch_AllSideMsgsNeedValidatorSender(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)

	l1 := fakeL1WithHead(t, 2*time.Millisecond, 0, 200)
	t.Cleanup(l1.Close)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	l1rc, err := rpc.Dial(l1.URL)
	require.NoError(t, err)
	cc.MainChainRPCClient, cc.MainChainClient, cc.MainChainTimeout = l1rc, ethclient.NewClient(l1rc), 5*time.Second
	cc.MainChainURL = l1.URL
	app.caller = cc

	n := 100
	hash := func() []byte {
		n++
		return common.BigToHash(new(big.Int).Lsh(big.NewInt(1), uint(n))).Bytes()
	}
	outsider := secp256k1.GenPrivKey().PubKey().Address().String()
	// The topup user is always the other party, so checking User instead of Proposer would fail.
	other := func(s string) string {
		if s == outsider {
			return validators[1].Signer
		}
		return outsider
	}
	msgs := map[string]func(sender string) sdk.Msg{
		"topup": func(s string) sdk.Msg {
			return &topupTypes.MsgTopupTx{Proposer: s, User: other(s), TxHash: hash()}
		},
		"validator join": func(s string) sdk.Msg { return &stakeTypes.MsgValidatorJoin{From: s, ValId: 9, TxHash: hash()} },
		"stake update":   func(s string) sdk.Msg { return &stakeTypes.MsgStakeUpdate{From: s, ValId: 1, TxHash: hash()} },
		"signer update":  func(s string) sdk.Msg { return &stakeTypes.MsgSignerUpdate{From: s, ValId: 1, TxHash: hash()} },
		"validator exit": func(s string) sdk.Msg { return &stakeTypes.MsgValidatorExit{From: s, ValId: 1, TxHash: hash()} },
	}
	for name, mk := range msgs {
		tx := func(sender string) sdk.Tx {
			b := app.GetTxConfig().NewTxBuilder()
			require.NoError(t, b.SetMsgs(mk(sender)))
			return b.GetTx()
		}
		before := speculativeQueued()
		app.requestReceiptsForTx(ctx, tx(outsider))
		require.Equal(t, before, speculativeQueued(), "%s from a non-validator must not be prefetched", name)

		app.requestReceiptsForTx(ctx, tx(validators[1].Signer))
		require.Equal(t, before+1, speculativeQueued(), "%s from a validator is prefetched", name)
	}
}

// Operators can turn the mempool (CheckTx) prefetch off; the vote path still uses the store.
func TestReceiptPrefetch_CanBeDisabled(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)

	l1 := fakeL1WithHead(t, 2*time.Millisecond, 0, 200)
	t.Cleanup(l1.Close)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	l1rc, err := rpc.Dial(l1.URL)
	require.NoError(t, err)
	cc.MainChainRPCClient, cc.MainChainClient, cc.MainChainTimeout = l1rc, ethclient.NewClient(l1rc), 5*time.Second
	cc.MainChainURL = l1.URL
	app.caller = cc

	t.Cleanup(func() { helper.SetTestDisableMempoolReceiptPrefetch(false) })
	helper.SetTestDisableMempoolReceiptPrefetch(true)

	b := app.GetTxConfig().NewTxBuilder()
	require.NoError(t, b.SetMsgs(&clerkTypes.MsgEventRecord{From: validators[1].Signer, TxHash: common.HexToHash("0xabc2").Hex()}))
	before := speculativeQueued()
	app.requestReceiptsForTx(ctx, b.GetTx())
	require.Equal(t, before, speculativeQueued(), "disabled: no prefetch from the mempool")

	helper.SetTestDisableMempoolReceiptPrefetch(false)
	app.requestReceiptsForTx(ctx, b.GetTx())
	require.Equal(t, before+1, speculativeQueued(), "default (flag unset): prefetch is on")
}

// Through the real CheckTx path: a tx that names a validator as its signer but is signed by
// another key fails signature checks before the prefetch decorator runs, and a correctly
// signed tx from a non-validator passes the ante chain but is not prefetched.
func TestReceiptPrefetch_SignedCheckTxCannotSpoofValidatorSender(t *testing.T) {
	priv, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)

	l1 := fakeL1WithHead(t, 2*time.Millisecond, 0, 200)
	t.Cleanup(l1.Close)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	l1rc, err := rpc.Dial(l1.URL)
	require.NoError(t, err)
	cc.MainChainRPCClient, cc.MainChainClient, cc.MainChainTimeout = l1rc, ethclient.NewClient(l1rc), 5*time.Second
	cc.MainChainURL = l1.URL
	app.caller = cc

	self := priv.PubKey().Address().String()
	seq := app.AccountKeeper.GetAccount(ctx, sdk.AccAddress(priv.PubKey().Address())).GetSequence()
	topup := func(proposer string, n int64) sdk.Msg {
		return topupTypes.NewMsgTopupTx(proposer, self, math.NewInt(2_000_000_000_000_000_000),
			common.BigToHash(big.NewInt(30000+n)).Bytes(), 0, 100)
	}

	before := speculativeQueued()
	spoof, err := buildSignedTxWithSequence(topup(validators[1].Signer, 1), ctx, priv, app, seq)
	require.NoError(t, err)
	resp, err := app.CheckTx(&abci.RequestCheckTx{Tx: spoof, Type: abci.CheckTxType_New})
	require.NoError(t, err)
	require.NotEqual(t, abci.CodeTypeOK, resp.Code, "a validator sender signed by another key is rejected")
	require.Equal(t, before, speculativeQueued(), "and never prefetched")

	own, err := buildSignedTxWithSequence(topup(self, 2), ctx, priv, app, seq)
	require.NoError(t, err)
	resp, err = app.CheckTx(&abci.RequestCheckTx{Tx: own, Type: abci.CheckTxType_New})
	require.NoError(t, err)
	require.Equal(t, abci.CodeTypeOK, resp.Code, "a correctly signed non-validator tx passes the ante chain: %s", resp.Log)
	require.Equal(t, before, speculativeQueued(), "but is not prefetched")
}

// A validator's checkpoint ACK starts its root chain read in CheckTx, so the vote does not start
// it inside its short window. Only the ACK number the side handler can accept is read, and an
// ACK from a non-validator starts nothing.
func TestReceiptPrefetch_CheckpointAckStartsRootChainRead(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	app.caller = cc

	expected := uint64(1)
	if last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx); err == nil {
		expected = last.Id + 1
	}
	ackTx := func(from string, number uint64) sdk.Tx {
		b := app.GetTxConfig().NewTxBuilder()
		require.NoError(t, b.SetMsgs(&checkpointTypes.MsgCpAck{From: from, Number: number, Proposer: from, StartBlock: 0, EndBlock: 255, RootHash: make([]byte, 32)}))
		return b.GetTx()
	}
	outsider := secp256k1.GenPrivKey().PubKey().Address().String()

	app.requestReceiptsForTx(ctx, ackTx(outsider, expected))
	require.Zero(t, helper.HeaderReadsForTest(cc), "an ACK from a non-validator starts no read")
	app.requestReceiptsForTx(ctx, ackTx(validators[1].Signer, expected+5))
	require.Zero(t, helper.HeaderReadsForTest(cc), "an ACK number the handler would reject starts no read")
	app.requestReceiptsForTx(ctx, ackTx(validators[1].Signer, expected))
	require.Equal(t, 1, helper.HeaderReadsForTest(cc), "a validator's ACK starts the root chain read")
}

// A new checkpoint starts its Bor reads in CheckTx only when it is the one the side handler can
// accept: from the current proposer, starting right after the last checkpoint. A validator join
// sent by a validator starts its stake manager read; from a non-validator it starts nothing.
func TestReceiptPrefetch_CheckpointAndJoinStartTheirReads(t *testing.T) {
	_, app, ctx, valKeys := SetupAppWithABCICtxAndValidators(t, 4)
	validators := app.StakeKeeper.GetAllValidators(ctx)
	t.Cleanup(func() { helper.SetTestPrivPubKey(secp256k1.GenPrivKey()) })
	helper.SetTestPrivPubKey(valKeys[0])
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	app.caller = cc

	valSet, err := app.StakeKeeper.GetValidatorSet(ctx)
	require.NoError(t, err)
	proposer := valSet.Proposer.Signer
	notProposer := validators[0].Signer
	if notProposer == proposer {
		notProposer = validators[1].Signer
	}
	start := uint64(0)
	if last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx); err == nil {
		start = last.EndBlock + 1
	}
	chainParams, err := app.ChainManagerKeeper.GetParams(ctx)
	require.NoError(t, err)
	bor := fakeL1WithHead(t, 0, 0, start+255+chainParams.BorChainTxConfirmations)
	t.Cleanup(bor.Close)
	client, err := rpc.Dial(bor.URL)
	require.NoError(t, err)
	t.Cleanup(client.Close)
	cc.BorChainClient = ethclient.NewClient(client)
	txOf := func(msg sdk.Msg) sdk.Tx {
		b := app.GetTxConfig().NewTxBuilder()
		require.NoError(t, b.SetMsgs(msg))
		return b.GetTx()
	}
	cp := func(from string, s uint64) sdk.Tx {
		return txOf(&checkpointTypes.MsgCheckpoint{Proposer: from, StartBlock: s, EndBlock: s + 255, RootHash: make([]byte, 32), AccountRootHash: make([]byte, 32), BorChainId: "1"})
	}

	app.requestReceiptsForTx(ctx, cp(notProposer, start))
	app.requestReceiptsForTx(ctx, cp(proposer, start+1000))
	require.Zero(t, helper.CheckpointRootReadsForTest(cc), "only the current proposer's next checkpoint is read")
	app.requestReceiptsForTx(ctx, cp(proposer, start))
	require.Eventually(t, func() bool { return helper.CheckpointRootReadsForTest(cc) == 1 }, time.Second, time.Millisecond)

	outsider := secp256k1.GenPrivKey().PubKey().Address().String()
	join := func(from string) sdk.Tx {
		return txOf(&stakeTypes.MsgValidatorJoin{From: from, ValId: 9, TxHash: make([]byte, 32)})
	}
	app.requestReceiptsForTx(ctx, join(outsider))
	require.Zero(t, helper.ValidatorReadsForTest(cc), "a join from a non-validator starts nothing")
	app.requestReceiptsForTx(ctx, join(validators[1].Signer))
	require.Equal(t, 1, helper.ValidatorReadsForTest(cc), "a validator's join starts the stake manager read")
}

type pendingAckRPC struct {
	header string
	calls  atomic.Int32
}

func (l *pendingAckRPC) Call(ctx context.Context, _ map[string]any, _ string) (string, error) {
	l.calls.Add(1)
	select {
	case <-time.After(350 * time.Millisecond):
		return l.header, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestExtendVote_PendingCheckpointAckAcrossBlocks(t *testing.T) {
	priv, app, ctx, keys := SetupAppWithABCICtx(t)
	forkHeights{zurich: 1}.set(t)
	vals := app.StakeKeeper.GetAllValidators(ctx)
	proposer := vals[0].Signer
	root := common.HexToHash("0x3456")
	l1 := &pendingAckRPC{header: fmt.Sprintf("0x%x%064x%064x%064x%064x", root.Bytes(), 0, 63, 1, common.HexToAddress(proposer).Big())}
	server := rpc.NewServer("test", 4, time.Second)
	require.NoError(t, server.RegisterName("eth", l1))
	t.Cleanup(server.Stop)
	client := rpc.DialInProc(server)
	t.Cleanup(client.Close)
	caller, err := helper.NewContractCaller()
	require.NoError(t, err)
	caller.MainChainRPCClient, caller.MainChainClient, caller.MainChainTimeout = client, ethclient.NewClient(client), time.Second
	caller.BorChainRPCClient, caller.BorChainClient = client, ethclient.NewClient(client)
	app.caller, app.CheckpointKeeper.IContractCaller = caller, caller

	ctx = ctx.WithBlockHeight(3)
	require.NoError(t, app.CheckpointKeeper.SetCheckpointBuffer(ctx, checkpointTypes.Checkpoint{Id: 1, Proposer: proposer, EndBlock: 63, RootHash: root.Bytes(), Timestamp: 1000}))
	msg := checkpointTypes.NewMsgCpAck(priv.PubKey().Address().String(), 1, proposer, 0, 63, root.Bytes())
	tx, err := buildSignedTx(&msg, ctx, priv, app)
	require.NoError(t, err)
	hash := common.HexToHash("0x1234").Bytes()
	vote := func(height int64, txs ...[]byte) []sidetxs.SideTxResponse {
		blockCtx := ctx.WithBlockHeight(height)
		commit, _, _, err := buildExtensionCommits(t, app, hash, vals, keys, height-1, nil)
		require.NoError(t, err)
		res, err := app.ExtendVoteHandler()(blockCtx, &abci.RequestExtendVote{Txs: append([][]byte{commit}, txs...), Hash: hash, Height: height, Time: time.Unix(1000+height, 0)})
		require.NoError(t, err)
		var ve sidetxs.VoteExtension
		require.NoError(t, ve.Unmarshal(res.VoteExtension))
		return ve.SideTxResponses
	}

	require.Empty(t, vote(3, tx))
	time.Sleep(4 * time.Second)
	require.Empty(t, vote(4))
	time.Sleep(3 * time.Second)
	res := vote(5, tx)
	require.Len(t, res, 1)
	require.Equal(t, sidetxs.Vote_VOTE_YES, res[0].Result)
	require.GreaterOrEqual(t, l1.calls.Load(), int32(2))
}

func TestVoteReadRetriesFollowCommittedState(t *testing.T) {
	_, app, ctx, _ := SetupAppWithABCICtxAndValidators(t, 4)
	joined := app.StakeKeeper.GetAllValidators(ctx)[0].ValId
	const pendingValidator = uint64(10000)
	lastID, err := app.CheckpointKeeper.GetAckCount(ctx)
	require.NoError(t, err)
	const lastEnd = uint64(900)
	require.NoError(t, app.CheckpointKeeper.AddCheckpoint(ctx, checkpointTypes.Checkpoint{Id: lastID + 1, EndBlock: lastEnd}))
	require.NoError(t, app.CheckpointKeeper.IncrementAckCount(ctx))
	caller, err := helper.NewContractCaller()
	require.NoError(t, err)
	srv := fakeL1(t, 100*time.Millisecond)
	t.Cleanup(srv.Close)
	client, err := rpc.Dial(srv.URL)
	require.NoError(t, err)
	t.Cleanup(client.Close)
	caller.BorChainClient = ethclient.NewClient(client)
	caller.MainChainClient = caller.BorChainClient
	t.Cleanup(caller.CloseVoteReads)
	caller.MainChainTimeout, caller.BorChainTimeout = time.Second, time.Second
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x2"), caller.BorChainClient)
	require.NoError(t, err)
	window, cancel := context.WithCancel(context.Background())
	cancel()
	vote := helper.WithVoteReceipts(window)
	for _, id := range []uint64{joined, pendingValidator} {
		_, err := caller.GetValidatorInfo(vote, id, inst)
		require.ErrorIs(t, err, context.Canceled)
	}
	for _, start := range []uint64{lastEnd, lastEnd + 1} {
		_, err := caller.CheckIfBlocksExist(helper.WithCheckpointRead(vote, start, start+2, 256, 6), start+8)
		require.ErrorIs(t, err, context.Canceled)
	}
	app.pruneVoteReadRetries(ctx, caller)
	var joins, starts []uint64
	caller.PruneVoteReadRetries(func(id uint64) bool { joins = append(joins, id); return true },
		func(start uint64) bool { starts = append(starts, start); return true })
	require.Equal(t, []uint64{pendingValidator}, joins)
	require.Equal(t, []uint64{lastEnd + 1}, starts)
}

func TestOrdinaryCheckTxSkipsValidatorState(t *testing.T) {
	_, app, ctx, _ := SetupAppWithABCICtxAndValidators(t, 1)
	forkHeights{phuket: 1, zurich: 1, ithaca: 1, kyoto: 1}.set(t)
	cc, err := helper.NewContractCaller()
	require.NoError(t, err)
	app.caller = cc
	b := app.GetTxConfig().NewTxBuilder()
	require.NoError(t, b.SetMsgs(&banktypes.MsgSend{}))
	// Any keeper read would dereference the missing multistore.
	app.requestReceiptsForTx(ctx.WithMultiStore(nil), b.GetTx())
}

func TestExpiredWindowUsesInitialReceiptScan(t *testing.T) {
	_, app, ctx, _ := SetupAppWithABCICtxAndValidators(t, 1)
	b := app.GetTxConfig().NewTxBuilder()
	require.NoError(t, b.SetMsgs(&banktypes.MsgSend{}))
	var calls int
	app.SetTxDecoder(func([]byte) (sdk.Tx, error) { calls++; return b.GetTx(), nil })
	txs := [][]byte{{1}, {2}, {3}}
	inputs := app.sideTxInputs(txs)
	require.Zero(t, inputs.count)
	require.Empty(t, inputs.hashes)
	start := time.Now().Add(-time.Second)
	_, _, cancel := app.prepareSideTxWork(ctx, inputs, true, true, start, start.Add(time.Second), app.Logger())
	cancel()
	require.Equal(t, len(txs), calls)
}

func TestAppCloseStopsVoteReads(t *testing.T) {
	_, app, _, _ := SetupAppWithABCICtxAndValidators(t, 1)
	c, err := helper.NewContractCaller()
	require.NoError(t, err)
	app.caller = c
	require.True(t, c.AllowMempoolRead("abc"))
	require.NoError(t, app.Close())
	require.False(t, c.AllowMempoolRead("abc"))
	require.False(t, c.WarmReceiptStore())
}

func TestReceiptScanStopsForMilestoneAndDeadline(t *testing.T) {
	_, app, ctx, _ := SetupAppWithABCICtxAndValidators(t, 1)
	h := common.HexToHash("0x71")
	b := app.GetTxConfig().NewTxBuilder()
	require.NoError(t, b.SetMsgs(&topupTypes.MsgTopupTx{TxHash: h.Bytes()}))
	tx := b.GetTx()
	var calls int
	app.SetTxDecoder(func([]byte) (sdk.Tx, error) { calls++; return tx, nil })
	inputs := app.sideTxInputs([][]byte{{1}, {2}, {3}})
	require.Equal(t, 1, calls)
	require.Equal(t, []common.Hash{h}, inputs.hashes)
	start := time.Now().Add(-time.Second)
	_, _, cancel := app.prepareSideTxWork(ctx, inputs, true, true, start, start.Add(time.Second), app.Logger())
	cancel()
	require.Equal(t, 1, calls)
	require.Equal(t, []common.Hash{h}, inputs.collect(app, time.Time{}))
	require.Equal(t, 3, calls)
}

func TestAuxiliaryPrefetchHonorsSenderBudget(t *testing.T) {
	_, app, ctx, _ := SetupAppWithABCICtxAndValidators(t, 4)
	c, err := helper.NewContractCaller()
	require.NoError(t, err)
	t.Cleanup(c.CloseVoteReads)
	vals, err := app.StakeKeeper.GetValidatorSet(ctx)
	require.NoError(t, err)
	sender := vals.Proposer.Signer
	start, number := uint64(0), uint64(1)
	if last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx); err == nil {
		start, number = last.EndBlock+1, last.Id+1
	}
	for c.AllowMempoolRead(sender) {
	}
	app.prefetchCheckpoint(ctx, c, &checkpointTypes.MsgCheckpoint{Proposer: sender, StartBlock: start, EndBlock: start + 255})
	app.prefetchValidatorJoin(ctx, c, &stakeTypes.MsgValidatorJoin{From: sender, ValId: 100})
	app.prefetchCheckpointAck(ctx, c, &checkpointTypes.MsgCpAck{From: sender, Number: number})
	require.Zero(t, helper.ValidatorReadsForTest(c))
	require.Zero(t, helper.HeaderReadsForTest(c))
	require.Zero(t, helper.CheckpointRootReadsForTest(c))
}

func TestReceiptScanKeepsResponseCap(t *testing.T) {
	_, app, _, _ := SetupAppWithABCICtxAndValidators(t, 1)
	cfg := app.GetTxConfig()
	var decoded int
	app.SetTxDecoder(func(raw []byte) (sdk.Tx, error) {
		decoded++
		b := cfg.NewTxBuilder()
		if raw[0] == 0 {
			return nil, fmt.Errorf("empty transaction")
		}
		if raw[0] == 1 {
			require.NoError(t, b.SetMsgs(&banktypes.MsgSend{}))
		} else {
			require.NoError(t, b.SetMsgs(&topupTypes.MsgTopupTx{TxHash: common.BigToHash(big.NewInt(int64(raw[0]))).Bytes()}))
		}
		return b.GetTx(), nil
	})
	raw := make([][]byte, maxSideTxResponsesCount+3)
	for i := range raw {
		raw[i] = []byte{byte(i)}
	}
	in := app.sideTxInputs(raw)
	require.Equal(t, 3, decoded)
	require.Len(t, in.collect(app, time.Time{}), maxSideTxResponsesCount)
	require.Equal(t, maxSideTxResponsesCount, in.count)
	require.Equal(t, maxSideTxResponsesCount+2, decoded)
}

func TestReceiptRegistrationReportsRejectedWork(t *testing.T) {
	app := &HeimdallApp{caller: &helper.ContractCaller{}}
	require.True(t, app.requestReceipts(nil, time.Now()))
	require.False(t, app.requestReceipts([]common.Hash{common.HexToHash("0x1")}, time.Now()))
}
