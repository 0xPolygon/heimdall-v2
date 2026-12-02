package keeper_test

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"

	corestore "cosmossdk.io/core/store"
	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

	res, err := stakeKeeper.NewQueryServer(&keeper).GetValidatorStake(ctx, &types.QueryValidatorStakeRequest{Id: 1})
	require.Equal(t, codes.Internal, status.Code(err))
	require.Nil(t, res)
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

// A Polygon staking event whose store reads or writes fail is not applied. Its nonce stays
// unconsumed, so it is relayed again, and nothing after it is skipped.
func TestPolygonEventsStoreFaults(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	helper.SetPolygonStakingAddress(helper.DefaultPolygonStakingAddress)
	t.Cleanup(func() {
		helper.SetNativeStakingHeight(0)
		helper.SetPolygonStakingAddress("")
	})

	const relayer = "0x00000000000000000000000000000000000000f1"
	txHash := common.Hash{1}.Bytes()
	pubKey := secp256k1.GenPrivKey().PubKey().Bytes()

	type env struct {
		ctx    sdk.Context
		keeper *stakeKeeper.Keeper
		store  func() corestore.KVStore
		logIdx uint64
	}
	post := func(e *env, msg sdk.Msg) error { return postHandle(t, e.keeper, e.ctx.WithBlockHeight(5), msg) }
	next := func(e *env) uint64 { e.logIdx++; return e.logIdx }
	stakeUpdate := func(valID, nonce uint64) func(*env) error {
		return func(e *env) error {
			return post(e, types.NewMsgPolygonStakeUpdate(relayer, valID, tenthsOfPOL(30), math.ZeroInt(), txHash, next(e), 10, nonce))
		}
	}
	register := func(valID uint64) func(*env) error {
		return func(e *env) error {
			return post(e, types.NewMsgPolygonValidatorRegister(relayer, valID, pubKey, txHash, next(e), 10, 1))
		}
	}
	signerUpdate := func(valID, nonce uint64) func(*env) error {
		return func(e *env) error {
			return post(e, types.NewMsgPolygonSignerUpdate(relayer, valID, secp256k1.GenPrivKey().PubKey().Bytes(), txHash, next(e), 10, nonce))
		}
	}
	exit := func(valID, nonce uint64) func(*env) error {
		return func(e *env) error {
			return post(e, types.NewMsgPolygonValidatorExit(relayer, valID, txHash, next(e), 10, nonce))
		}
	}
	endBlock := func(e *env) error {
		_, err := e.keeper.EndBlocker(e.ctx.WithBlockHeight(5))
		return err
	}
	all := func(steps ...func(*env) error) func(*env) error {
		return func(e *env) error {
			for _, step := range steps {
				if err := step(e); err != nil {
					return err
				}
			}
			return nil
		}
	}
	garbage := func(key []byte) func(*env) error {
		return func(e *env) error { return e.store().Set(key, []byte{0xff}) }
	}
	pendingKey := binary.BigEndian.AppendUint64(append([]byte{}, types.PendingValidatorKey...), 1_000_000)

	tests := []struct {
		name string
		// prefix is where the store fails: reads when failReads is set, writes otherwise
		prefix    []byte
		failReads bool
		prepare   func(*env) error
		op        func(*env) error
	}{
		{name: "sequence lookup", prefix: types.PolygonSequenceKey, failReads: true, op: stakeUpdate(1, 1)},
		{name: "sequence write", prefix: types.PolygonSequenceKey, op: stakeUpdate(1, 1)},
		{name: "stake record write", prefix: types.ValidatorStakeKey, op: stakeUpdate(1, 1)},
		{name: "voting power write", prefix: types.ValidatorsKey, op: stakeUpdate(1, 1)},
		{name: "unreadable stake record", prepare: garbage(stakeRecordKey(1)), op: stakeUpdate(1, 1)},
		{name: "signer lookup for the voting power", prefix: types.SignerKey, failReads: true, prepare: stakeUpdate(1, 1), op: stakeUpdate(1, 2)},
		{name: "registration with unreadable parameters", prepare: garbage(types.NativeStakingParamsKey), op: register(1_000_000)},
		{name: "registration write", prefix: types.PendingValidatorKey, op: register(1_000_000)},
		{name: "signer change lookup", prefix: types.PendingValidatorKey, failReads: true, op: signerUpdate(1, 1)},
		{name: "signer change of a pending validator", prefix: types.PendingValidatorKey, prepare: register(1_000_000), op: signerUpdate(1_000_000, 2)},
		{name: "exit lookup", prefix: types.PendingValidatorKey, failReads: true, op: exit(1, 1)},
		{name: "exit of a pending validator", prefix: types.PendingValidatorKey, prepare: register(1_000_000), op: exit(1_000_000, 2)},
		{name: "admission with unreadable pending validators", prepare: all(register(1_000_000), garbage(pendingKey)), op: endBlock},
		{name: "admission with unreadable parameters", prepare: all(register(1_000_000), garbage(types.NativeStakingParamsKey)), op: endBlock},
		{name: "admission with an unreadable stake record", prepare: all(register(1_000_000), garbage(stakeRecordKey(1_000_000))), op: endBlock},
		{name: "admission write", prefix: types.PendingValidatorKey, prepare: all(register(1_000_000), stakeUpdate(1_000_000, 2)), op: endBlock},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key := storetypes.NewKVStoreKey(types.StoreKey)
			failWrites, failReads := false, false
			storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: tc.prefix, fail: &failWrites, failReads: &failReads}
			ctx, keeper := newGenesisTestKeeper(t, storeService, key)
			keeper.InitGenesis(ctx, exportedGenesis(t))
			e := &env{ctx: ctx, keeper: &keeper, store: func() corestore.KVStore { return storeService.KVStoreService.OpenKVStore(ctx) }}

			if tc.prepare != nil {
				require.NoError(t, tc.prepare(e))
			}
			failWrites, failReads = tc.prefix != nil && !tc.failReads, tc.failReads
			require.Error(t, tc.op(e))
		})
	}

	t.Run("stake migration", func(t *testing.T) {
		helper.SetEventsHubAddress("0x00000000000000000000000000000000000000E5")
		t.Cleanup(func() { helper.SetEventsHubAddress("") })
		migrate := func(e *env) error {
			return post(e, types.NewMsgStakeMigration(relayer, 1, tenthsOfPOL(40), tenthsOfPOL(60), false, txHash, 3, 4, 10, 2))
		}

		for name, fault := range map[string]struct {
			prefix  []byte
			garbage []byte
		}{
			"sequence write":          {prefix: types.StakeSequenceKey},
			"stake record write":      {prefix: types.ValidatorStakeKey},
			"validator write":         {prefix: types.ValidatorsKey},
			"unreadable stake record": {garbage: stakeRecordKey(1)},
		} {
			key := storetypes.NewKVStoreKey(types.StoreKey)
			failWrites := false
			storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: fault.prefix, fail: &failWrites}
			ctx, keeper := newGenesisTestKeeper(t, storeService, key)
			keeper.InitGenesis(ctx, exportedGenesis(t))
			e := &env{ctx: ctx, keeper: &keeper}

			if fault.garbage != nil {
				require.NoError(t, storeService.KVStoreService.OpenKVStore(ctx).Set(fault.garbage, []byte{0xff}))
			}
			failWrites = fault.prefix != nil
			require.Error(t, migrate(e), name)
		}
	})

	// a validator ID mapped to a signer that has no validator record
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx, keeper := newGenesisTestKeeper(t, runtime.NewKVStoreService(key), key)
	keeper.InitGenesis(ctx, exportedGenesis(t))
	require.NoError(t, keeper.SetValidatorStake(ctx, types.NewValidatorStake(50)))
	keeper.SetValidatorIDToSignerAddr(ctx, 50, types.SignerAddress(pubKey))
	require.Error(t, stakeUpdate(50, 1)(&env{ctx: ctx, keeper: &keeper}))
}

// The stake list decides what Ethereum counts, so a store fault while it is built, snapshotted
// or applied must fail the operation, not produce a shorter list.
func TestStakeListStoreFaults(t *testing.T) {
	helper.SetNativeStakingHeight(1)
	t.Cleanup(func() { helper.SetNativeStakingHeight(0) })

	type env struct {
		ctx    sdk.Context
		keeper *stakeKeeper.Keeper
		store  corestore.KVStore
	}
	endBlock := func(e *env) error {
		_, err := e.keeper.EndBlocker(e.ctx.WithBlockHeight(5))
		return err
	}
	polygonStake := func(valID uint64) func(*env) error {
		return func(e *env) error {
			stake, err := e.keeper.GetValidatorStake(e.ctx, valID)
			require.NoError(t, err)
			stake.PolygonStake, stake.PolygonNonce = tenthsOfPOL(10), 1
			return e.keeper.SetValidatorStake(e.ctx, stake)
		}
	}
	held := func(mutate func(*types.ValidatorStake)) func(*env) error {
		return func(e *env) error {
			stake, err := e.keeper.GetValidatorStake(e.ctx, 1)
			require.NoError(t, err)
			stake.Registration, stake.PolygonNonce = types.Registration_REGISTRATION_POLYGON, 1
			mutate(&stake)
			return e.keeper.SetValidatorStake(e.ctx, stake)
		}
	}
	heldExit := held(func(s *types.ValidatorStake) { s.PendingExitNonce = 1 })
	heldSigner := held(func(s *types.ValidatorStake) {
		s.PendingSignerPubKey, s.PendingSignerNonce = secp256k1.GenPrivKey().PubKey().Bytes(), 1
	})
	reflecting := types.StakeList{Nonces: []types.ReflectedNonce{{ValId: 1, Nonce: 1}}}
	applySigned := func(e *env) error { return e.keeper.ApplySignedStakeList(e.ctx, reflecting) }
	accept := func(e *env) error { return e.keeper.AcceptStakeList(e.ctx, reflecting) }
	weights := func(e *env) error {
		_, err := e.keeper.CheckpointWeights(e.ctx, &types.StakeList{})
		return err
	}
	garbage := func(key []byte) func(*env) error {
		return func(e *env) error { return e.store.Set(key, []byte{0xff}) }
	}
	all := func(steps ...func(*env) error) func(*env) error {
		return func(e *env) error {
			for _, step := range steps {
				if err := step(e); err != nil {
					return err
				}
			}
			return nil
		}
	}
	unknownSigner := func(e *env) error {
		e.keeper.SetValidatorIDToSignerAddr(e.ctx, 50, types.SignerAddress(secp256k1.GenPrivKey().PubKey().Bytes()))
		stake := types.NewValidatorStake(50)
		stake.PolygonStake = tenthsOfPOL(10)
		return e.keeper.SetValidatorStake(e.ctx, stake)
	}
	listKey := binary.BigEndian.AppendUint64(append([]byte{}, types.StakeListKey...), 3)

	tests := []struct {
		name      string
		prefix    []byte
		failReads bool
		prepare   func(*env) error
		op        func(*env) error
	}{
		{name: "stake record of a validator entering the set", prepare: garbage(stakeRecordKey(2)), op: endBlock},
		{name: "stake record while building the list", prepare: all(endBlock, garbage(stakeRecordKey(500))), op: endBlock},
		{name: "signer lookup while building the list", prefix: types.SignerKey, failReads: true, prepare: all(polygonStake(1), endBlock), op: endBlock},
		{name: "validator record while building the list", prepare: all(endBlock, unknownSigner), op: endBlock},
		{name: "stake list write", prefix: types.StakeListKey, prepare: polygonStake(1), op: endBlock},
		{name: "stored stake list", prepare: garbage(listKey), op: endBlock},
		{name: "status changes clear", prefix: types.StatusChangeKey, prepare: all(polygonStake(1), accept), op: endBlock},
		{name: "weights with an unreadable stake record", prepare: garbage(stakeRecordKey(1)), op: weights},
		{name: "signed list with an unreadable stake record", prepare: garbage(stakeRecordKey(1)), op: applySigned},
		{name: "signed list making an exit effective", prefix: types.ValidatorStakeKey, prepare: heldExit, op: applySigned},
		{name: "signed list making a signer change effective", prefix: types.ValidatorsKey, failReads: true, prepare: heldSigner, op: applySigned},
		{name: "accepted list with an unreadable stake record", prepare: garbage(stakeRecordKey(1)), op: accept},
		{name: "accepted list moving a nonce", prefix: types.StatusChangeKey, prepare: polygonStake(1), op: accept},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key := storetypes.NewKVStoreKey(types.StoreKey)
			failWrites, failReads := false, false
			storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: tc.prefix, fail: &failWrites, failReads: &failReads}
			ctx, keeper := newGenesisTestKeeper(t, storeService, key)
			keeper.InitGenesis(ctx, exportedGenesis(t))
			e := &env{ctx: ctx, keeper: &keeper, store: storeService.KVStoreService.OpenKVStore(ctx)}

			if tc.prepare != nil {
				require.NoError(t, tc.prepare(e))
			}
			failWrites, failReads = tc.prefix != nil && !tc.failReads, tc.failReads
			require.Error(t, tc.op(e))
		})
	}

	// a signed list that makes nothing effective writes nothing
	key := storetypes.NewKVStoreKey(types.StoreKey)
	failWrites := false
	storeService := failingStoreService{KVStoreService: runtime.NewKVStoreService(key), prefix: types.ValidatorStakeKey, fail: &failWrites}
	ctx, keeper := newGenesisTestKeeper(t, storeService, key)
	keeper.InitGenesis(ctx, exportedGenesis(t))
	e := &env{ctx: ctx, keeper: &keeper}
	require.NoError(t, polygonStake(1)(e))
	failWrites = true
	require.NoError(t, applySigned(e))
}
