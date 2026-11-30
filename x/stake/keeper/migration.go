package keeper

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics/api"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

var stakeMigrationMethod = sdk.MsgTypeURL(&types.MsgStakeMigration{})

// migration is a StakeMigrated or ValidatorMigrated event that EventsHub logged for a validator's
// stake update.
type migration struct {
	logIndex  uint64
	amount    *big.Int
	validator bool
}

// findMigrations returns the migration events in the receipt that belong to the validator's
// stake update with the given Ethereum nonce. A stake update with one beside it is a migration,
// and one without is not: both handlers check the receipt for it, so a migration cannot be
// applied as an unbond, nor an unbond as a migration.
func (k *Keeper) findMigrations(receipt *ethTypes.Receipt, valID, nonce uint64) []migration {
	hub := helper.GetEventsHubAddress()

	var found []migration
	for _, log := range receipt.Logs {
		// Most logs of a staking transaction are not EventsHub's. The decoders would refuse them
		// too, after searching the receipt for each.
		if log.Address != common.HexToAddress(hub) {
			continue
		}

		index := uint64(log.Index)
		if event, err := k.contractCaller.DecodeStakeMigratedEvent(hub, receipt, index); err == nil && eventIs(valID, nonce, event.ValidatorId, event.Nonce) {
			found = append(found, migration{logIndex: index, amount: event.Amount})
		}
		if event, err := k.contractCaller.DecodeValidatorMigratedEvent(hub, receipt, index); err == nil && eventIs(valID, nonce, event.ValidatorId, event.Nonce) {
			found = append(found, migration{logIndex: index, amount: event.Amount, validator: true})
		}
	}

	return found
}

// isMigration reports whether the stake update in the receipt has a migration event beside it.
// Before the native staking fork, and on a network with no EventsHub set, nothing can migrate.
func (k *Keeper) isMigration(ctx sdk.Context, receipt *ethTypes.Receipt, valID, nonce uint64) bool {
	if !helper.IsNativeStaking(ctx.BlockHeight()) || helper.GetEventsHubAddress() == "" {
		return false
	}

	return len(k.findMigrations(receipt, valID, nonce)) > 0
}

// SideHandleMsgStakeMigration votes YES when the Ethereum receipt holds the stake update and
// exactly one migration event for it, both as the message relays them.
func (s *sideMsgServer) SideHandleMsgStakeMigration(ctx sdk.Context, msgI sdk.Msg) sidetxs.Vote {
	var err error
	defer recordStakeMetric(api.SideHandleMsgStakeMigrationMethod, api.SideType, time.Now(), &err)

	if err = s.verifyStakeMigration(ctx, msgI); err != nil {
		s.k.Logger(ctx).Error("Stake migration is not valid", hmTypes.LogKeyError, err)
		return sidetxs.Vote_VOTE_NO
	}

	return sidetxs.Vote_VOTE_YES
}

func (s *sideMsgServer) verifyStakeMigration(ctx sdk.Context, msgI sdk.Msg) error {
	msg, ok := msgI.(*types.MsgStakeMigration)
	if !ok {
		return errors.New(helper.ErrTypeMismatch("MsgStakeMigration"))
	}
	params, errParams := s.k.cmKeeper.GetParams(ctx)
	if err := errors.Join(s.k.unprocessedMigration(ctx, ctx.BlockHeight(), msg), errParams); err != nil {
		return err
	}
	receipt := helper.FetchAndValidateReceipt(ctx, s.k.contractCaller, helper.ReceiptValidationParams{
		TxHash:         msg.TxHash,
		MsgBlockNumber: msg.BlockNumber,
		Confirmations:  params.MainChainTxConfirmations,
		ModuleName:     types.ModuleName,
	}, s.k.Logger(ctx))
	if receipt == nil {
		return errors.New("no confirmed receipt for the migration")
	}

	update, err := s.k.contractCaller.DecodeValidatorStakeUpdateEvent(params.ChainParams.StakingInfoAddress, receipt, msg.LogIndex)
	if err != nil {
		return err
	}
	if update.ValidatorId.Uint64() != msg.ValId || update.Nonce.Uint64() != msg.Nonce || update.NewAmount.Cmp(msg.NewAmount.BigInt()) != 0 {
		return errors.New("message does not match the stake update in the receipt")
	}

	migrations := s.k.findMigrations(receipt, msg.ValId, msg.Nonce)
	if len(migrations) != 1 {
		return fmt.Errorf("the stake update has %d migration events beside it, not one", len(migrations))
	}
	if m := migrations[0]; m.logIndex != msg.MigrationLogIndex || m.validator != msg.ValidatorMigration || m.amount.Cmp(msg.MigratedAmount.BigInt()) != 0 {
		return errors.New("message does not match the migration event in the receipt")
	}

	return nil
}

// unprocessedMigration checks that the message can be taken at height: native staking is active
// there with an EventsHub set, the message is well-formed, its validator is known and its stake
// update is unprocessed.
func (k *Keeper) unprocessedMigration(ctx context.Context, height int64, msg *types.MsgStakeMigration) error {
	if !helper.IsNativeStaking(height) || helper.GetEventsHubAddress() == "" {
		return types.ErrInvalidMsg.Wrap("native staking is not active")
	}
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	if _, err := k.GetValidatorFromValID(ctx, msg.ValId); err != nil {
		return types.ErrNoValidator.Wrap(err.Error())
	}
	if k.HasStakingSequence(ctx, helper.CalculateSequence(height, msg.BlockNumber, msg.LogIndex)) {
		return errors.New(hmTypes.ErrMsgOldEventsNotAllowed)
	}

	return nil
}

// PostHandleMsgStakeMigration applies an approved migration. The POL that left the validator's
// Ethereum stake counts as in transit until a Polygon stake update reports it landed, so the
// voting power does not move. A validator migration also hands the validator's key changes and
// exits to Polygon.
func (s *sideMsgServer) PostHandleMsgStakeMigration(ctx sdk.Context, msgI sdk.Msg, sideTxResult sidetxs.Vote) error {
	var err error
	defer recordStakeMetric(api.PostHandleMsgStakeMigrationMethod, api.PostType, time.Now(), &err)

	msg, ok := msgI.(*types.MsgStakeMigration)
	if !ok {
		err = errors.New(helper.ErrTypeMismatch("MsgStakeMigration"))
		return err
	}
	if !helper.IsSideTxApproved(sideTxResult) {
		err = errors.New(hmTypes.ErrMsgSideTxRejected)
		return err
	}

	if err = s.k.applyStakeMigration(ctx, msg); err != nil {
		s.k.Logger(ctx).Error("Stake migration not applied", hmTypes.LogKeyValidatorID, msg.ValId, hmTypes.LogKeyError, err)
		return err
	}

	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeStakeMigration,
		sdk.NewAttribute(sdk.AttributeKeyModule, types.AttributeValueCategory),
		sdk.NewAttribute(hmTypes.AttributeKeyTxHash, common.Bytes2Hex(ctx.TxBytes())),
		sdk.NewAttribute(hmTypes.AttributeKeySideTxResult, sideTxResult.String()),
		sdk.NewAttribute(types.AttributeKeyValidatorID, strconv.FormatUint(msg.ValId, 10)),
		sdk.NewAttribute(types.AttributeKeyValidatorNonce, strconv.FormatUint(msg.Nonce, 10)),
	))

	return nil
}

func (k *Keeper) applyStakeMigration(ctx sdk.Context, msg *types.MsgStakeMigration) error {
	// post-handlers apply the transaction voted on at the previous height
	if err := k.unprocessedMigration(ctx, ctx.BlockHeight()-1, msg); err != nil {
		return err
	}
	sequence := helper.CalculateSequence(ctx.BlockHeight(), msg.BlockNumber, msg.LogIndex)

	validator, errValidator := k.GetValidatorFromValID(ctx, msg.ValId)
	stake, errStake := k.GetValidatorStake(ctx, msg.ValId)
	if err := errors.Join(errValidator, errStake); err != nil {
		return err
	}
	if msg.Nonce != validator.Nonce+1 {
		return errors.New(helper.ErrIncorrectNonceDuringPostHandle("StakeMigration"))
	}

	stake.EthereumStake = msg.NewAmount
	stake.Migrated = stake.Migrated.Add(msg.MigratedAmount)
	if msg.ValidatorMigration {
		stake.Registration = types.Registration_REGISTRATION_MIGRATED
	}

	validator.Nonce, validator.LastUpdated = msg.Nonce, sequence
	validator.VotingPower = stake.VotingPower()
	if validator.EndEpoch != 0 {
		validator.VotingPower = 0
	}

	return errors.Join(
		k.SetValidatorStake(ctx, stake),
		k.AddValidator(ctx, validator),
		k.SetStakingSequence(ctx, sequence),
	)
}
