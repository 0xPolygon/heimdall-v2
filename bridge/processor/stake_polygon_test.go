package processor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	"github.com/RichardKnop/machinery/v1/tasks"
	"github.com/cometbft/cometbft/crypto/secp256k1"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/contracts/eventshub"
	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
	"github.com/0xPolygon/heimdall-v2/contracts/stakinginfo"
	"github.com/0xPolygon/heimdall-v2/helper"
	staketypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

var polygonEventMsgs = map[string]sdk.Msg{
	helper.ValidatorRegisteredEvent: &staketypes.MsgPolygonValidatorRegister{},
	helper.SignerUpdatedEvent:       &staketypes.MsgPolygonSignerUpdate{},
	helper.ValidatorExitedEvent:     &staketypes.MsgPolygonValidatorExit{},
	helper.StakeUpdateEvent:         &staketypes.MsgPolygonStakeUpdate{},
}

// eventLog decodes the JSON log that stakeEventLog builds.
func eventLog(t *testing.T, contractABI *abi.ABI, eventName string, validatorID, nonce int64) types.Log {
	t.Helper()

	var vLog types.Log
	require.NoError(t, json.Unmarshal([]byte(stakeEventLog(t, contractABI, eventName, validatorID, nonce)), &vLog))

	return vLog
}

// polygonStakingFixture is a StakingProcessor whose Heimdall reports the Polygon nonce it has
// applied for every validator, or the HTTP status set.
type polygonStakingFixture struct {
	sp        *StakingProcessor
	applied   atomic.Uint64
	status    atomic.Int64
	broadcast *broadcastResult
	logs      bytes.Buffer
}

func newPolygonStakingFixture(t *testing.T) *polygonStakingFixture {
	t.Helper()
	useLiveEvents(t)

	f := &polygonStakingFixture{broadcast: &broadcastResult{response: &sdk.TxResponse{}}}
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	base := newStubbedCheckpointProcessor(t, cdc, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/stake/validator-stake/") {
			t.Errorf("unexpected heimdall path: %s", r.URL.Path)
			return
		}
		if code := f.status.Load(); code != 0 {
			w.WriteHeader(int(code))
			return
		}
		_, _ = fmt.Fprintf(w, `{"stake":{"val_id":"10","polygon_nonce":"%d"}}`, f.applied.Load())
	})

	key := helper.GetPrivKey()
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	if len(key) > 0 {
		t.Cleanup(func() { helper.SetTestPrivPubKey(key) })
	}

	stakingABI, err := polygonstaking.PolygonstakingMetaData.GetAbi()
	require.NoError(t, err)

	f.sp = &StakingProcessor{polygonStakingAbi: stakingABI}
	f.sp.Logger, f.sp.cliCtx, f.sp.txBroadcaster = log.NewLogger(&f.logs, log.ColorOption(false)), base.cliCtx, f.broadcast

	return f
}

// run runs the relay task and returns what it logged.
func (f *polygonStakingFixture) run(t *testing.T, eventName, payload string) (string, error) {
	t.Helper()
	f.logs.Reset()

	task, err := tasks.NewWithSignature(f.sp.sendPolygonStakingEventToHeimdall, &tasks.Signature{})
	require.NoError(t, err)
	err = f.sp.sendPolygonStakingEventToHeimdall(task.Context, eventName, payload)

	return f.logs.String(), err
}

func TestPolygonStakingTask(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	for eventName, want := range polygonEventMsgs {
		t.Run(eventName, func(t *testing.T) {
			f := newPolygonStakingFixture(t)
			payload := stakeEventLog(t, f.sp.polygonStakingAbi, eventName, 10, 5)
			var later tasks.ErrRetryTaskLater

			// Heimdall has to apply nonces 3 and 4 first
			f.applied.Store(2)
			logs, err := f.run(t, eventName, payload)
			require.ErrorAs(t, err, &later)
			require.Equal(t, 3*util.StakeNonceRetryDelay, later.RetryIn())
			require.Contains(t, logs, fmt.Sprintf(infoMsgIgnoringNonceOutOfOrder, eventName))
			require.Zero(t, f.broadcast.calls)

			// Heimdall cannot be asked
			f.status.Store(http.StatusInternalServerError)
			logs, err = f.run(t, eventName, payload)
			require.ErrorAs(t, err, &later)
			require.Contains(t, logs, errMsgFetchPolygonNonce)
			require.Zero(t, f.broadcast.calls)
			f.status.Store(0)

			// the event is the validator's next: it is relayed, and the task waits to see it applied
			f.applied.Store(4)
			logs, err = f.run(t, eventName, payload)
			require.ErrorAs(t, err, &later)
			require.Equal(t, util.StakeNonceRetryDelay, later.RetryIn())
			require.Contains(t, logs, helper.LogReceivedTaskToSend(eventName))
			require.Equal(t, 1, f.broadcast.calls)
			require.IsType(t, want, f.broadcast.last)
			relayed, ok := f.broadcast.last.(staketypes.PolygonStakingMsg)
			require.True(t, ok)
			require.Equal(t, uint64(10), relayed.GetValId())
			require.Equal(t, uint64(5), relayed.GetNonce())

			for _, done := range []uint64{5, 6} {
				f.applied.Store(done)
				logs, err = f.run(t, eventName, payload)
				require.NoError(t, err)
				require.Contains(t, logs, infoMsgPolygonEventApplied)
				require.Equal(t, 1, f.broadcast.calls)
			}
		})
	}

	t.Run("an event that cannot be read ends the task", func(t *testing.T) {
		f := newPolygonStakingFixture(t)
		var later tasks.ErrRetryTaskLater

		logs, err := f.run(t, helper.StakeUpdateEvent, "{")
		require.Error(t, err)
		require.False(t, errors.As(err, &later))
		require.Contains(t, logs, errMsgUnmarshallingEvent)
		require.NotContains(t, logs, errMsgParsingEvent)

		logs, err = f.run(t, "Unknown", stakeEventLog(t, f.sp.polygonStakingAbi, helper.StakeUpdateEvent, 10, 5))
		require.ErrorContains(t, err, "no message relays")
		require.False(t, errors.As(err, &later))
		require.Contains(t, logs, errMsgParsingEvent)
		require.Zero(t, f.broadcast.calls)
	})
}

// The mempool check tells apart two validators' relays of the same event from different events.
func TestEventPayloadOfNativeStakingMessages(t *testing.T) {
	t.Parallel()

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	pubKey := append([]byte{0x04}, make([]byte, 64)...)
	hash := common.HexToHash("0xaa").Bytes()
	build := func(from string, nonce uint64) []sdk.Msg {
		return []sdk.Msg{
			staketypes.NewMsgStakeMigration(from, 7, math.OneInt(), math.OneInt(), false, hash, 4, 5, 900, nonce),
			staketypes.NewMsgPolygonValidatorRegister(from, 7, pubKey, hash, 4, 900, nonce),
			staketypes.NewMsgPolygonStakeUpdate(from, 7, math.OneInt(), math.OneInt(), hash, 4, 900, nonce),
			staketypes.NewMsgPolygonSignerUpdate(from, 7, pubKey, hash, 4, 900, nonce),
			staketypes.NewMsgPolygonValidatorExit(from, 7, hash, 4, 900, nonce),
		}
	}
	mine := build("0x00000000000000000000000000000000000000f1", 3)
	theirs := build("0x00000000000000000000000000000000000000f2", 3)
	next := build("0x00000000000000000000000000000000000000f1", 4)

	_, ok := eventPayload(&staketypes.Validator{})
	require.False(t, ok)

	for i, msg := range mine {
		payload, ok := eventPayload(msg)
		require.True(t, ok, "%T", msg)
		require.NotNil(t, payload)
		require.True(t, sameEventMsg(cdc, msg, theirs[i]), "%T", msg)
		require.False(t, sameEventMsg(cdc, msg, next[i]), "%T", msg)
	}
}

func TestPolygonStakingMsg(t *testing.T) {
	t.Parallel()

	stakingABI, err := polygonstaking.PolygonstakingMetaData.GetAbi()
	require.NoError(t, err)
	const from = "0x00000000000000000000000000000000000000f1"
	pubKey := append([]byte{0x04}, make([]byte, 64)...)

	for eventName, want := range polygonEventMsgs {
		vLog := eventLog(t, stakingABI, eventName, 7, 3)
		vLog.BlockNumber, vLog.Index = 900, 4

		msg, err := polygonStakingMsg(stakingABI, eventName, &vLog, from)
		require.NoError(t, err, eventName)
		require.IsType(t, want, msg)
		require.Equal(t, uint64(7), msg.GetValId())
		require.Equal(t, uint64(3), msg.GetNonce())
		require.Equal(t, vLog.TxHash.Bytes(), msg.GetTxHash())
		require.Equal(t, uint64(4), msg.GetLogIndex())
		require.Equal(t, uint64(900), msg.GetBlockNumber())
		require.NoError(t, msg.ValidateBasic(), eventName)

		switch msg := msg.(type) {
		case *staketypes.MsgPolygonValidatorRegister:
			require.Equal(t, from, msg.From)
			require.Equal(t, pubKey, msg.SignerPubKey)
		case *staketypes.MsgPolygonSignerUpdate:
			require.Equal(t, pubKey, msg.NewSignerPubKey)
		case *staketypes.MsgPolygonStakeUpdate:
			require.True(t, msg.Stake.Equal(math.OneInt()))
			require.True(t, msg.Landed.Equal(math.OneInt()))
		}

	}

	// a log that is not the event's
	for eventName := range polygonEventMsgs {
		msg, err := polygonStakingMsg(stakingABI, eventName, &types.Log{Topics: []common.Hash{common.HexToHash("0x01")}}, from)
		require.Error(t, err, eventName)
		require.Nil(t, msg, eventName)
	}
}

func TestStakeUpdateMsg(t *testing.T) {
	// Not parallel: sets the global EventsHub address.
	const from = "0x00000000000000000000000000000000000000f1"
	hub := common.HexToAddress("0x00000000000000000000000000000000000000bb")
	prevHub := helper.GetEventsHubAddress()
	t.Cleanup(func() { helper.SetEventsHubAddress(prevHub) })

	stakingInfoABI, err := stakinginfo.StakinginfoMetaData.GetAbi()
	require.NoError(t, err)
	hubABI, err := eventshub.EventshubMetaData.GetAbi()
	require.NoError(t, err)

	updateLog := eventLog(t, stakingInfoABI, helper.StakeUpdateEvent, 7, 3)
	updateLog.BlockNumber, updateLog.Index = 900, 4
	update, err := helper.UnpackLogAs[stakinginfo.StakinginfoStakeUpdate](stakingInfoABI, helper.StakeUpdateEvent, &updateLog)
	require.NoError(t, err)

	migrationLog := func(eventName string, validatorID, nonce int64, index uint) *types.Log {
		vLog := eventLog(t, hubABI, eventName, validatorID, nonce)
		vLog.Address, vLog.Index = hub, index
		return &vLog
	}

	var receipt *types.Receipt
	var receiptErr error
	asked := 0
	sp := &StakingProcessor{}
	sp.contractCaller = &helper.ContractCaller{EventsHubABI: *hubABI}
	sp.receiptOf = func(_ context.Context, txHash common.Hash) (*types.Receipt, error) {
		asked++
		require.Equal(t, updateLog.TxHash, txHash)
		return receipt, receiptErr
	}
	build := func() (sdk.Msg, error) {
		return sp.stakeUpdateMsg(context.Background(), from, update, &updateLog)
	}
	wantUpdate, err := staketypes.NewMsgStakeUpdate(from, 7, math.OneInt(), updateLog.TxHash.Bytes(), 4, 900, 3)
	require.NoError(t, err)

	// a network with no EventsHub has no migrations to look for
	helper.SetEventsHubAddress("")
	msg, err := build()
	require.NoError(t, err)
	require.Equal(t, wantUpdate, msg)
	require.Zero(t, asked)

	helper.SetEventsHubAddress(hub.Hex())

	// a stake update with no migration beside it: another validator's and another nonce's do not count
	receipt = &types.Receipt{Logs: []*types.Log{
		&updateLog,
		migrationLog(helper.StakeMigratedEvent, 8, 3, 5),
		migrationLog(helper.StakeMigratedEvent, 7, 2, 6),
	}}
	msg, err = build()
	require.NoError(t, err)
	require.Equal(t, wantUpdate, msg)
	require.Equal(t, 1, asked)

	for eventName, validatorMigration := range map[string]bool{helper.StakeMigratedEvent: false, helper.ValidatorMigratedEvent: true} {
		receipt = &types.Receipt{Logs: []*types.Log{&updateLog, migrationLog(eventName, 7, 3, 9)}}
		msg, err = build()
		require.NoError(t, err)
		require.Equal(t, staketypes.NewMsgStakeMigration(
			from, 7, math.OneInt(), math.OneInt(), validatorMigration, updateLog.TxHash.Bytes(), 4, 9, 900, 3,
		), msg, eventName)
	}

	receipt = nil
	_, err = build()
	require.ErrorContains(t, err, "no receipt")

	receiptErr = errors.New("ethereum unreachable")
	_, err = build()
	require.ErrorIs(t, err, receiptErr)
}
