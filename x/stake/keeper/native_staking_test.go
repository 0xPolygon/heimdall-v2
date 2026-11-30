package keeper_test

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	stakeKeeper "github.com/0xPolygon/heimdall-v2/x/stake/keeper"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

func tenthsOfPOL(n int64) math.Int {
	return math.NewInt(n).Mul(math.NewIntWithDecimal(1, 17))
}

// stakeRecordKey is the store key of a validator's stake record, built by hand to plant a value
// the keeper cannot decode.
func stakeRecordKey(valID uint64) []byte {
	return binary.BigEndian.AppendUint64(append([]byte{}, types.ValidatorStakeKey...), valID)
}

// A stake record that cannot be read must stop the event that needs it, not count as no stake.
func TestValidatorStakeUnreadableRecord(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	t.Cleanup(func() { helper.SetNativeStakingHeight(0) })

	key := storetypes.NewKVStoreKey(types.StoreKey)
	storeService := runtime.NewKVStoreService(key)
	ctx, keeper := newGenesisTestKeeper(t, storeService, key)
	exported := exportedGenesis(t)
	keeper.InitGenesis(ctx, exported)
	val := exported.Validators[0]

	require.NoError(t, storeService.OpenKVStore(ctx).Set(stakeRecordKey(val.ValId), []byte{0xff}))

	_, err := keeper.GetValidatorStake(ctx, val.ValId)
	require.Error(t, err)
	require.NotErrorIs(t, err, types.ErrNoValidator)

	_, err = keeper.GetValidatorStakes(ctx)
	require.Error(t, err)
	require.PanicsWithError(t, "error exporting native staking: "+err.Error(), func() { keeper.ExportGenesis(ctx) })

	msg, err := types.NewMsgStakeUpdate(val.Signer, val.ValId, tenthsOfPOL(50), common.Hash{}.Bytes(), 0, 10, val.Nonce+1)
	require.NoError(t, err)
	require.Error(t, postHandle(t, &keeper, ctx.WithBlockHeight(5), msg))

	stored, err := keeper.GetValidatorFromValID(ctx, val.ValId)
	require.NoError(t, err)
	require.Equal(t, val.VotingPower, stored.VotingPower)
	require.Equal(t, val.Nonce, stored.Nonce)
}

func TestValidatorStakeUnreadableValidator(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	failWrites, failReads := false, false
	storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: types.SignerKey, fail: &failWrites, failReads: &failReads}
	ctx, keeper := newGenesisTestKeeper(t, storeService, key)
	keeper.InitGenesis(ctx, exportedGenesis(t))

	unknown, err := keeper.GetValidatorStake(ctx, 99)
	require.NoError(t, err)
	require.True(t, unknown.Equal(types.NewValidatorStake(99)), "an unknown validator has nothing staked")

	// an ID mapped to a signer that has no validator record
	keeper.SetValidatorIDToSignerAddr(ctx, 50, secp256k1.GenPrivKey().PubKey().Address().String())
	_, err = keeper.GetValidatorStake(ctx, 50)
	require.ErrorContains(t, err, "error while fetching the validator from the store")

	failReads = true
	_, err = keeper.GetValidatorStake(ctx, 1)
	require.ErrorContains(t, err, "store read failed")
}

func TestValidatorStakeUnwritableRecord(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	t.Cleanup(func() { helper.SetNativeStakingHeight(0) })

	key := storetypes.NewKVStoreKey(types.StoreKey)
	fail := false
	storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: types.ValidatorStakeKey, fail: &fail}
	ctx, keeper := newGenesisTestKeeper(t, storeService, key)
	keeper.InitGenesis(ctx, exportedGenesis(t))
	fail = true

	require.ErrorContains(t, keeper.SetValidatorStake(ctx, types.NewValidatorStake(1)), "store write failed")
	require.PanicsWithError(t,
		"error importing native staking while initializing stake genesis: store write failed",
		func() {
			keeper.InitGenesis(ctx, &types.GenesisState{ValidatorStakes: []types.ValidatorStake{types.NewValidatorStake(1)}})
		},
	)

	pubKey := secp256k1.GenPrivKey().PubKey()
	msg, err := types.NewMsgValidatorJoin(pubKey.Address().String(), 60, 1, tenthsOfPOL(50), pubKey, common.Hash{}.Bytes(), 0, 20, 1)
	require.NoError(t, err)
	require.ErrorContains(t, postHandle(t, &keeper, ctx.WithBlockHeight(5), msg), "store write failed")

	_, err = keeper.GetValidatorFromValID(ctx, 60)
	require.Error(t, err, "a validator whose stake cannot be recorded does not join")
}

// A store entry the keeper cannot decode must surface as an error wherever the records are
// created or read: the record lists have no gaps, so nothing may be skipped.
func TestRecordsUnreadableStore(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	t.Cleanup(func() { helper.SetNativeStakingHeight(0) })

	endBlock := func(ctx sdk.Context, keeper *stakeKeeper.Keeper) error {
		_, err := keeper.EndBlocker(ctx.WithBlockHeight(5))
		return err
	}
	closePeriod := func(ctx sdk.Context, keeper *stakeKeeper.Keeper) error {
		return keeper.RecordMilestoneVotes(ctx, 1, 1000, nil)
	}
	queryStatus := func(ctx sdk.Context, keeper *stakeKeeper.Keeper) error {
		_, err := stakeKeeper.NewQueryServer(keeper).GetValidatorStatusRecords(ctx.WithBlockTime(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)), allRecordsRequest())
		return err
	}
	queryReports := func(ctx sdk.Context, keeper *stakeKeeper.Keeper) error {
		_, err := stakeKeeper.NewQueryServer(keeper).GetParticipationReports(ctx.WithBlockTime(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC)), allRecordsRequest())
		return err
	}
	export := func(ctx sdk.Context, keeper *stakeKeeper.Keeper) (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = r.(error)
			}
		}()
		keeper.ExportGenesis(ctx)
		return nil
	}
	recordKey := func(prefix []byte) []byte { return binary.BigEndian.AppendUint64(append([]byte{}, prefix...), 1) }

	tests := []struct {
		name string
		key  []byte
		op   func(sdk.Context, *stakeKeeper.Keeper) error
	}{
		{"status record while creating the next one", recordKey(types.ValidatorStatusRecordKey), endBlock},
		{"status record while serving the list", recordKey(types.ValidatorStatusRecordKey), queryStatus},
		{"participation report while creating the next one", recordKey(types.ParticipationReportKey), closePeriod},
		{"participation report while serving the list", recordKey(types.ParticipationReportKey), queryReports},
		{"open participation period", types.ParticipationPeriodKey, closePeriod},
		{"parameters", types.NativeStakingParamsKey, closePeriod},
		{"open participation period on export", types.ParticipationPeriodKey, export},
		{"parameters on export", types.NativeStakingParamsKey, export},
		{"stake record of a validator in the set", stakeRecordKey(1), closePeriod},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key := storetypes.NewKVStoreKey(types.StoreKey)
			storeService := runtime.NewKVStoreService(key)
			ctx, keeper := newGenesisTestKeeper(t, storeService, key)
			keeper.InitGenesis(ctx, exportedGenesis(t))

			require.NoError(t, tc.op(ctx, &keeper), "the operation works on a healthy store")
			require.NoError(t, storeService.OpenKVStore(ctx).Set(tc.key, []byte{0xff}))
			require.Error(t, tc.op(ctx, &keeper))
		})
	}
}

func TestRecordsWithoutAValidatorSet(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	t.Cleanup(func() { helper.SetNativeStakingHeight(0) })

	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx, keeper := newGenesisTestKeeper(t, runtime.NewKVStoreService(key), key)

	_, err := keeper.EndBlocker(ctx.WithBlockHeight(5))
	require.Error(t, err)
	require.Error(t, keeper.RecordMilestoneVotes(ctx, 1, 1000, nil))
}

func TestRecordsUnwritableStore(t *testing.T) {
	for _, prefix := range [][]byte{types.ParticipationReportKey, types.ParticipationPeriodKey} {
		key := storetypes.NewKVStoreKey(types.StoreKey)
		fail := false
		storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: prefix, fail: &fail}
		ctx, keeper := newGenesisTestKeeper(t, storeService, key)
		keeper.InitGenesis(ctx, exportedGenesis(t))
		fail = true

		// the first call writes the open period, the second the report
		err := errors.Join(keeper.RecordMilestoneVotes(ctx, 1, 10, nil), keeper.RecordMilestoneVotes(ctx, 11, 1000, nil))
		require.ErrorContains(t, err, "store write failed")
	}
}

func postHandle(t *testing.T, keeper *stakeKeeper.Keeper, ctx sdk.Context, msg sdk.Msg) error {
	t.Helper()

	return stakeKeeper.NewSideMsgServerImpl(keeper).PostTxHandler(sdk.MsgTypeURL(msg))(ctx, msg, sidetxs.Vote_VOTE_YES)
}
