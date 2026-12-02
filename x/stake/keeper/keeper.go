package keeper

import (
	"context"

	"cosmossdk.io/collections"
	addresscodec "cosmossdk.io/core/address"
	storetypes "cosmossdk.io/core/store"
	"cosmossdk.io/log"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	cmKeeper "github.com/0xPolygon/heimdall-v2/x/chainmanager/keeper"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// Keeper stores all stake related data
type Keeper struct {
	cdc          codec.BinaryCodec
	storeService storetypes.KVStoreService
	schema       collections.Schema

	checkpointKeeper      types.CheckpointKeeper
	milestoneKeeper       types.MilestoneKeeper
	bankKeeper            types.BankKeeper
	cmKeeper              cmKeeper.Keeper
	validatorAddressCodec addresscodec.Codec
	contractCaller        helper.IContractCaller

	validators   collections.Map[string, types.Validator]
	validatorSet collections.Map[[]byte, types.ValidatorSet]
	signer       collections.Map[uint64, string]
	sequences    collections.Map[string, bool]
	lastBlockTxs collections.Item[types.LastBlockTxs]

	validatorStakes        collections.Map[uint64, types.ValidatorStake]
	validatorStatusRecords collections.Map[uint64, types.ValidatorStatusRecord]
	participationReports   collections.Map[uint64, types.ParticipationReport]
	participationPeriod    collections.Item[types.ParticipationPeriod]
	nativeStakingParams    collections.Item[types.Params]
	pendingValidators      collections.Map[uint64, types.PendingValidator]
	polygonSequences       collections.KeySet[string]
	stakeLists             collections.Map[uint64, types.StakeList]
	statusChanges          collections.KeySet[uint64]

	setupComplete bool
}

// NewKeeper creates a new stake Keeper instance
func NewKeeper(
	cdc codec.BinaryCodec,
	storeService storetypes.KVStoreService,
	bankKeeper types.BankKeeper,
	cmKeeper cmKeeper.Keeper,
	validatorAddressCodec addresscodec.Codec,
	contractCaller helper.IContractCaller,
) Keeper {
	sb := collections.NewSchemaBuilder(storeService)

	k := Keeper{
		storeService:          storeService,
		cdc:                   cdc,
		bankKeeper:            bankKeeper,
		cmKeeper:              cmKeeper,
		validatorAddressCodec: validatorAddressCodec,
		contractCaller:        contractCaller,

		validators:   collections.NewMap(sb, types.ValidatorsKey, "validator", collections.StringKey, codec.CollValue[types.Validator](cdc)),
		validatorSet: collections.NewMap(sb, types.ValidatorSetKey, "validator_set", collections.BytesKey, codec.CollValue[types.ValidatorSet](cdc)),
		sequences:    collections.NewMap(sb, types.StakeSequenceKey, "stake_sequence", collections.StringKey, collections.BoolValue),
		signer:       collections.NewMap(sb, types.SignerKey, "signer", collections.Uint64Key, collections.StringValue),
		lastBlockTxs: collections.NewItem(sb, types.LastBlockTxsKey, "last_block_txs", codec.CollValue[types.LastBlockTxs](cdc)),

		validatorStakes:        collections.NewMap(sb, types.ValidatorStakeKey, "validator_stake", collections.Uint64Key, codec.CollValue[types.ValidatorStake](cdc)),
		validatorStatusRecords: collections.NewMap(sb, types.ValidatorStatusRecordKey, "validator_status_record", collections.Uint64Key, codec.CollValue[types.ValidatorStatusRecord](cdc)),
		participationReports:   collections.NewMap(sb, types.ParticipationReportKey, "participation_report", collections.Uint64Key, codec.CollValue[types.ParticipationReport](cdc)),
		participationPeriod:    collections.NewItem(sb, types.ParticipationPeriodKey, "participation_period", codec.CollValue[types.ParticipationPeriod](cdc)),
		nativeStakingParams:    collections.NewItem(sb, types.NativeStakingParamsKey, "native_staking_params", codec.CollValue[types.Params](cdc)),
		pendingValidators:      collections.NewMap(sb, types.PendingValidatorKey, "pending_validator", collections.Uint64Key, codec.CollValue[types.PendingValidator](cdc)),
		polygonSequences:       collections.NewKeySet(sb, types.PolygonSequenceKey, "polygon_sequence", collections.StringKey),
		stakeLists:             collections.NewMap(sb, types.StakeListKey, "stake_list", collections.Uint64Key, codec.CollValue[types.StakeList](cdc)),
		statusChanges:          collections.NewKeySet(sb, types.StatusChangeKey, "status_change", collections.Uint64Key),

		setupComplete: false,
	}

	// build the schema and set it in the keeper
	s, err := sb.Build()
	if err != nil {
		panic(err)
	}
	k.schema = s

	return k
}

// Logger returns a module-specific logger.
func (k Keeper) Logger(ctx context.Context) log.Logger {
	k.PanicIfSetupIsIncomplete()
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	return sdkCtx.Logger().With("module", "x/"+types.ModuleName)
}

// SetLastBlockTxs sets the last block's txs in the store
func (k Keeper) SetLastBlockTxs(ctx context.Context, txs [][]byte) error {
	k.PanicIfSetupIsIncomplete()
	blockTxs := types.LastBlockTxs{Txs: txs}
	return k.lastBlockTxs.Set(ctx, blockTxs)
}

// GetLastBlockTxs gets the last block's txs from the store
func (k Keeper) GetLastBlockTxs(ctx context.Context) (types.LastBlockTxs, error) {
	k.PanicIfSetupIsIncomplete()
	return k.lastBlockTxs.Get(ctx)
}

// SetCheckpointKeeper sets the checkpoint keeper in the stake keeper
// This solves the circular dependency between the two keepers
// The setupComplete flag is set to true after the checkpoint keeper is set, otherwise all the functions will panic
func (k *Keeper) SetCheckpointKeeper(checkpointKeeper types.CheckpointKeeper) {
	k.checkpointKeeper = checkpointKeeper
	k.setupComplete = true
}

// SetMilestoneKeeper sets the milestone keeper, which is built after the stake keeper. The
// stake module reads Polygon staking events only from Bor blocks a milestone has finalized.
func (k *Keeper) SetMilestoneKeeper(milestoneKeeper types.MilestoneKeeper) {
	k.milestoneKeeper = milestoneKeeper
}

// SetContractCaller sets the contract caller in the stake keeper
func (k *Keeper) SetContractCaller(contractCaller helper.IContractCaller) {
	k.contractCaller = contractCaller
}

// PanicIfSetupIsIncomplete panics if the setup is incomplete, meaning that the checkpointKeeper is not set
func (k *Keeper) PanicIfSetupIsIncomplete() {
	if !k.setupComplete {
		panic("stakeKeeper is not yet ready, checkpoint keeper is missing")
	}
}
