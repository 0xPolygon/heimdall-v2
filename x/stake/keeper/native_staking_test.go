package keeper_test

import (
	"encoding/binary"
	"testing"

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
	require.PanicsWithError(t, "error exporting the validator stakes: "+err.Error(), func() { keeper.ExportGenesis(ctx) })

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
		"error setting a validator stake while initializing stake genesis: store write failed",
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

func postHandle(t *testing.T, keeper *stakeKeeper.Keeper, ctx sdk.Context, msg sdk.Msg) error {
	t.Helper()

	return stakeKeeper.NewSideMsgServerImpl(keeper).PostTxHandler(sdk.MsgTypeURL(msg))(ctx, msg, sidetxs.Vote_VOTE_YES)
}
