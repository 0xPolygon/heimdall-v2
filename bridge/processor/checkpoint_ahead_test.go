package processor

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"testing"
	"time"

	"cosmossdk.io/log"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/secp256k1"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/contracts/rootchain"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/helper/mocks"
	chainmanagertypes "github.com/0xPolygon/heimdall-v2/x/chainmanager/types"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	staketypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

func waitingCheckpoint(number, start, end uint64, signedAt time.Time) checkpointtypes.SignedCheckpoint {
	return checkpointtypes.SignedCheckpoint{
		Checkpoint: checkpointtypes.Checkpoint{Id: number, StartBlock: start, EndBlock: end, Timestamp: uint64(signedAt.Unix())},
		SignData:   bytes.Repeat([]byte{byte(number)}, 224),
	}
}

// signWaiting adds a validator's signature over what was signed for the checkpoint.
func signWaiting(t *testing.T, waiting *checkpointtypes.SignedCheckpoint) {
	t.Helper()

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sig, err := crypto.Sign(crypto.Keccak256([]byte{0x01}, waiting.SignData), key)
	require.NoError(t, err)
	waiting.Signatures = append(waiting.Signatures, checkpointtypes.CheckpointSignature{
		ValidatorAddress: crypto.PubkeyToAddress(key.PublicKey).Bytes(),
		Signature:        sig,
	})
}

func TestAheadStart(t *testing.T) {
	t.Parallel()

	signedAt := time.Unix(1_800_000_000, 0)
	const bufferTime = 100 * time.Second
	waiting := []checkpointtypes.SignedCheckpoint{waitingCheckpoint(7, 100, 199, signedAt), waitingCheckpoint(8, 200, 299, signedAt)}

	require.False(t, isOverdue(waiting[0].Checkpoint, signedAt.Add(bufferTime-time.Second), bufferTime))
	require.True(t, isOverdue(waiting[0].Checkpoint, signedAt.Add(bufferTime), bufferTime))

	// the next checkpoint continues the last one signed
	start, ok := aheadStart(waiting, true, signedAt, bufferTime)
	require.True(t, ok)
	require.Equal(t, uint64(300), start)

	// not before checkpoints are signed ahead: the one that waits is not replaced
	_, ok = aheadStart(waiting[:1], false, signedAt, bufferTime)
	require.False(t, ok)

	// not while the oldest is overdue: it is signed again first
	_, ok = aheadStart(waiting, true, signedAt.Add(bufferTime), bufferTime)
	require.False(t, ok)
	number, ok := resignNumber(waiting, signedAt.Add(bufferTime), bufferTime)
	require.True(t, ok)
	require.Equal(t, uint64(7), number)
	_, ok = resignNumber(waiting, signedAt, bufferTime)
	require.False(t, ok)
	_, ok = resignNumber(nil, signedAt, bufferTime)
	require.False(t, ok)

	// nor while the last one signed is short: that one is signed again, with no wait
	waiting[1].Short = true
	_, ok = aheadStart(waiting, true, signedAt, bufferTime)
	require.False(t, ok)
	number, ok = resignNumber(waiting, signedAt, bufferTime)
	require.True(t, ok)
	require.Equal(t, uint64(8), number)

	// nor when as many wait as may
	full := make([]checkpointtypes.SignedCheckpoint, checkpointtypes.MaxSignedCheckpoints)
	for i := range full {
		full[i] = waitingCheckpoint(uint64(i+1), uint64(i)*100, uint64(i)*100+99, signedAt)
	}
	_, ok = aheadStart(full, true, signedAt, bufferTime)
	require.False(t, ok)
	_, ok = aheadStart(full[1:], true, signedAt, bufferTime)
	require.True(t, ok)
}

// aheadFixture is a CheckpointProcessor whose Heimdall serves the signed checkpoints and the
// current proposer set on it.
type aheadFixture struct {
	cp        *CheckpointProcessor
	signed    checkpointtypes.QuerySignedCheckpointsResponse
	proposer  string
	status    int
	broadcast *broadcastResult
	logs      bytes.Buffer
	self      string
}

func newAheadFixture(t *testing.T) *aheadFixture {
	t.Helper()

	registry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)

	key := helper.GetPrivKey()
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	if len(key) > 0 {
		t.Cleanup(func() { helper.SetTestPrivPubKey(key) })
	}
	self, err := helper.GetAddressString()
	require.NoError(t, err)

	f := &aheadFixture{proposer: self, self: self, broadcast: &broadcastResult{response: &sdk.TxResponse{}}}
	f.cp = newStubbedCheckpointProcessor(t, cdc, func(w http.ResponseWriter, r *http.Request) {
		if f.status != 0 {
			w.WriteHeader(f.status)
			return
		}
		var resp proto.Message
		switch r.URL.Path {
		case util.SignedCheckpointsURL:
			resp = &f.signed
		case util.CurrentProposerURL:
			resp = &staketypes.QueryCurrentProposerResponse{Validator: staketypes.Validator{Signer: f.proposer}}
		case util.ChainManagerParamsURL:
			resp = &chainmanagertypes.QueryParamsResponse{Params: chainmanagertypes.DefaultParams()}
		case util.CheckpointParamsURL:
			resp = &checkpointtypes.QueryParamsResponse{Params: checkpointtypes.DefaultParams()}
		case "/stake/proposers/1":
			resp = &staketypes.QueryProposersResponse{Proposers: []staketypes.Validator{{Signer: f.proposer}}}
		default:
			t.Errorf("unexpected heimdall path: %s", r.URL.Path)
			return
		}
		body, err := cdc.MarshalJSON(resp)
		require.NoError(t, err)
		_, _ = w.Write(body)
	})
	f.cp.Logger = log.NewLogger(&f.logs, log.ColorOption(false))
	f.cp.txBroadcaster = f.broadcast

	return f
}

func (f *aheadFixture) wait(checkpoints ...checkpointtypes.SignedCheckpoint) {
	f.signed = checkpointtypes.QuerySignedCheckpointsResponse{SignedCheckpoints: checkpoints, AcceptedStakeList: &staketypes.StakeList{}}
}

func TestProposeAhead(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	f := newAheadFixture(t)
	checkpointContext := &CheckpointContext{CheckpointParams: &checkpointtypes.Params{
		CheckpointBufferTime: time.Hour, AvgCheckpointLength: 256, MaxCheckpointLength: 1024,
	}}
	const notProposing = "not proposing a checkpoint"

	// nothing waits: the next checkpoint follows from what Ethereum holds
	require.False(t, f.cp.proposeAhead(checkpointContext, 5000))

	// until Ethereum has accepted a list, no checkpoint is proposed while a signed one waits:
	// it is not replaced
	f.signed.SignedCheckpoints = []checkpointtypes.SignedCheckpoint{waitingCheckpoint(7, 100, 199, time.Now())}
	require.True(t, f.cp.proposeAhead(checkpointContext, 5000))
	require.Contains(t, f.logs.String(), notProposing)
	require.Zero(t, f.broadcast.calls)
	f.logs.Reset()

	// the next one would start after the last signed, where Bor is not yet
	f.wait(waitingCheckpoint(7, 100, 199, time.Now()), waitingCheckpoint(8, 200, 299, time.Now()))
	require.True(t, f.cp.proposeAhead(checkpointContext, 250))
	require.Contains(t, f.logs.String(), "start=300")
	require.NotContains(t, f.logs.String(), notProposing)
	require.Zero(t, f.broadcast.calls)

	// the oldest is overdue
	f.wait(waitingCheckpoint(7, 100, 199, time.Now().Add(-2*time.Hour)))
	require.True(t, f.cp.proposeAhead(checkpointContext, 250))
	require.Contains(t, f.logs.String(), notProposing)

	// Heimdall cannot be asked: the caller goes by what Ethereum holds
	f.logs.Reset()
	f.status = http.StatusInternalServerError
	require.False(t, f.cp.proposeAhead(checkpointContext, 250))
	require.Contains(t, f.logs.String(), "error fetching the signed checkpoints")
}

// The proposer's bridge goes by the checkpoints that wait, not by what Ethereum holds, to find
// where the next checkpoint starts.
func TestSendCheckpointToHeimdallProposesAhead(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	f := newAheadFixture(t)
	f.wait(waitingCheckpoint(7, 100, 199, time.Now()), waitingCheckpoint(8, 200, 299, time.Now()))

	// Bor has not reached the block after the last signed checkpoint: nothing is proposed, and
	// Ethereum, for which this processor has no client, is not asked
	confirmations := chainmanagertypes.DefaultParams().BorChainTxConfirmations
	header, err := (&ethTypes.Header{Number: new(big.Int).SetUint64(confirmations + 250), Difficulty: big.NewInt(1)}).MarshalJSON()
	require.NoError(t, err)

	require.NoError(t, f.cp.sendCheckpointToHeimdall(string(header)))
	require.Contains(t, f.logs.String(), "start=300")
	require.Zero(t, f.broadcast.calls)
}

func TestResignOverdue(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	f := newAheadFixture(t)
	const bufferTime = time.Hour
	ctx := context.Background()
	const (
		asked  = "asked to have a waiting checkpoint signed again"
		failed = "error having a waiting checkpoint signed again"
	)

	// nothing waits, or the oldest still has time
	f.cp.resignOverdue(ctx, bufferTime)
	f.wait(waitingCheckpoint(7, 100, 199, time.Now()))
	f.cp.resignOverdue(ctx, bufferTime)
	require.Zero(t, f.broadcast.calls)

	// overdue, and another validator is the proposer
	f.wait(waitingCheckpoint(7, 100, 199, time.Now().Add(-2*bufferTime)), waitingCheckpoint(8, 200, 299, time.Now()))
	f.proposer = "0x00000000000000000000000000000000000000f1"
	f.cp.resignOverdue(ctx, bufferTime)
	require.Zero(t, f.broadcast.calls)
	require.Empty(t, f.logs.String())

	// this node is: it asks for the oldest to be signed again
	f.proposer = f.self
	f.cp.resignOverdue(ctx, bufferTime)
	require.Equal(t, 1, f.broadcast.calls)
	require.Equal(t, checkpointtypes.NewMsgCpResign(f.self, 7), f.broadcast.last)
	require.Contains(t, f.logs.String(), asked)
	require.NotContains(t, f.logs.String(), failed)

	// Heimdall refuses the request, or cannot be reached
	for _, refuse := range []func(){
		func() { f.broadcast.response = &sdk.TxResponse{Code: abci.CodeTypeOK + 1} },
		func() { f.broadcast.response, f.broadcast.err = nil, errors.New("heimdall unreachable") },
		func() { f.status = http.StatusInternalServerError },
	} {
		f.logs.Reset()
		refuse()
		f.cp.resignOverdue(ctx, bufferTime)
		require.Contains(t, f.logs.String(), failed)
		require.NotContains(t, f.logs.String(), asked)
	}
	require.Equal(t, 3, f.broadcast.calls)

	// a checkpoint short of Ethereum's count is signed again with no wait, wherever it stands,
	// and before checkpoints are signed ahead too
	f.status, f.broadcast.response, f.broadcast.err = 0, &sdk.TxResponse{}, nil
	short := waitingCheckpoint(8, 200, 299, time.Now())
	short.Short = true
	f.wait(waitingCheckpoint(7, 100, 199, time.Now()), short)
	f.cp.resignOverdue(ctx, bufferTime)
	require.Equal(t, checkpointtypes.NewMsgCpResign(f.self, 8), f.broadcast.last)

	short.Checkpoint.Id = 1
	f.signed = checkpointtypes.QuerySignedCheckpointsResponse{SignedCheckpoints: []checkpointtypes.SignedCheckpoint{short}}
	f.cp.resignOverdue(ctx, bufferTime)
	require.Equal(t, checkpointtypes.NewMsgCpResign(f.self, 1), f.broadcast.last)
	require.Equal(t, 5, f.broadcast.calls)
}

func TestSendWaitingCheckpointToRootChain(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	f := newAheadFixture(t)
	rootChainAddress := chainmanagertypes.DefaultParams().ChainParams.RootChainAddress
	instance := new(rootchain.Rootchain)
	run := func() error { return f.cp.sendWaitingCheckpointToRootChain("{}", 10) }
	// ethereum returns a RootChain whose last checkpointed block is the given one
	ethereum := func(lastChildBlock uint64) *mocks.IContractCaller {
		caller := mocks.NewIContractCaller(t)
		caller.On("GetRootChainInstance", rootChainAddress).Return(instance, nil).Once()
		caller.On("GetLastChildBlock", instance).Return(lastChildBlock, nil).Once()
		f.cp.rootChain = caller
		return caller
	}

	// nothing waits
	f.cp.rootChain = mocks.NewIContractCaller(t)
	require.NoError(t, run())

	// another validator is the proposer
	oldest := waitingCheckpoint(7, 100, 199, time.Now())
	signWaiting(t, &oldest)
	signWaiting(t, &oldest)
	f.wait(oldest, waitingCheckpoint(8, 200, 299, time.Now()))
	f.signed.AcceptedStakeList = &staketypes.StakeList{FromHeight: 4}
	f.proposer = "0x00000000000000000000000000000000000000f1"
	require.NoError(t, run())

	// this node is, and the oldest is what Ethereum takes next: it gets the signed bytes and the
	// list it holds
	f.proposer = f.self
	calldata := slices.Concat(oldest.SignData, f.signed.AcceptedStakeList.Encode())
	twoSignatures := mock.MatchedBy(func(sigs [][3]*big.Int) bool { return len(sigs) == 2 })
	ethereum(99).On("SendCheckpoint", calldata, twoSignatures, common.HexToAddress(rootChainAddress), instance).Return(nil).Once()
	require.NoError(t, run())

	sendFailed := errors.New("ethereum refused")
	ethereum(99).On("SendCheckpoint", calldata, mock.Anything, mock.Anything, instance).Return(sendFailed).Once()
	require.ErrorIs(t, run(), sendFailed)

	// Ethereum is behind or already past it: nothing is sent
	for _, lastChildBlock := range []uint64{0, 98, 100, 199} {
		ethereum(lastChildBlock)
		require.NoError(t, run(), "last child block %d", lastChildBlock)
	}

	// the first checkpoint of a chain starts at block 0, with nothing on Ethereum before it
	genesis := waitingCheckpoint(1, 0, 99, time.Now())
	signWaiting(t, &genesis)
	f.wait(genesis)
	ethereum(0).On("SendCheckpoint", mock.Anything, mock.Anything, mock.Anything, instance).Return(nil).Once()
	require.NoError(t, run())

	// a checkpoint Heimdall marked short is not submitted, and Ethereum is not asked
	genesis.Short = true
	f.wait(genesis)
	f.cp.rootChain = mocks.NewIContractCaller(t)
	require.NoError(t, run())
	require.Contains(t, f.logs.String(), infoMsgCpNotSubmittingShort)

	// no signature Heimdall holds is one Ethereum would count
	f.wait(waitingCheckpoint(1, 0, 99, time.Now()))
	ethereum(0)
	require.ErrorContains(t, run(), "no checkpoint sigs found")

	// Ethereum or Heimdall cannot be asked
	unreachable := errors.New("ethereum unreachable")
	caller := mocks.NewIContractCaller(t)
	caller.On("GetRootChainInstance", rootChainAddress).Return(nil, unreachable).Once()
	f.cp.rootChain = caller
	require.ErrorIs(t, run(), unreachable)

	caller = mocks.NewIContractCaller(t)
	caller.On("GetRootChainInstance", rootChainAddress).Return(instance, nil).Once()
	caller.On("GetLastChildBlock", instance).Return(uint64(0), unreachable).Once()
	f.cp.rootChain = caller
	require.ErrorIs(t, run(), unreachable)

	f.cp.rootChain = mocks.NewIContractCaller(t)
	f.status = http.StatusInternalServerError
	require.Error(t, run())
}

func TestCheckpointProcessorSubmitsThroughItsContractCaller(t *testing.T) {
	t.Parallel()

	cp := &CheckpointProcessor{}
	cp.contractCaller = &helper.ContractCaller{}
	require.Same(t, cp.contractCaller, cp.rootChainClient())
}
