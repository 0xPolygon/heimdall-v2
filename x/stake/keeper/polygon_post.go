package keeper

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"cosmossdk.io/collections"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics/api"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// nextPolygonEvent returns the validator's stake record when the message relays its next Polygon
// event: unprocessed, next by Polygon nonce, and at a height where native staking is active.
func (k *Keeper) nextPolygonEvent(ctx context.Context, height int64, msg types.PolygonStakingMsg) (types.ValidatorStake, error) {
	if !helper.IsNativeStaking(height) || helper.GetPolygonStakingAddress() == "" {
		return types.ValidatorStake{}, types.ErrInvalidMsg.Wrap("native staking is not active")
	}

	if err := msg.ValidateBasic(); err != nil {
		return types.ValidatorStake{}, err
	}

	processed, errSequence := k.polygonSequences.Has(ctx, types.PolygonSequence(msg.GetBlockNumber(), msg.GetLogIndex()))
	stake, errStake := k.GetValidatorStake(ctx, msg.GetValId())
	if err := errors.Join(errSequence, errStake); err != nil {
		return types.ValidatorStake{}, err
	}

	if processed {
		return types.ValidatorStake{}, errors.New(hmTypes.ErrMsgOldEventsNotAllowed)
	}
	if msg.GetNonce() != stake.PolygonNonce+1 {
		return types.ValidatorStake{}, fmt.Errorf("polygon nonce %d is not the next one after %d", msg.GetNonce(), stake.PolygonNonce)
	}

	return stake, nil
}

// PostHandlePolygonStakingMsg applies an approved Polygon staking event. The event's nonce is
// consumed even when it changes nothing, so the validator's later events are never blocked. Only
// a stake update that cannot be applied yet returns an error and is relayed again.
func (s *sideMsgServer) PostHandlePolygonStakingMsg(ctx sdk.Context, msgI sdk.Msg, sideTxResult sidetxs.Vote) error {
	var err error
	defer recordStakeMetric(api.PostHandlePolygonStakingMethod, api.PostType, time.Now(), &err)

	msg, ok := msgI.(types.PolygonStakingMsg)
	if !ok {
		err = errors.New(helper.ErrTypeMismatch("PolygonStakingMsg"))
		return err
	}
	if !helper.IsSideTxApproved(sideTxResult) {
		err = errors.New(hmTypes.ErrMsgSideTxRejected)
		return err
	}

	if err = s.k.applyPolygonEvent(ctx, msg); err != nil {
		s.k.Logger(ctx).Error("Polygon staking event not applied", "msg", sdk.MsgTypeURL(msgI), hmTypes.LogKeyError, err)
		return err
	}

	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypePolygonStaking,
		sdk.NewAttribute(sdk.AttributeKeyModule, types.AttributeValueCategory),
		sdk.NewAttribute(sdk.AttributeKeyAction, sdk.MsgTypeURL(msgI)),
		sdk.NewAttribute(hmTypes.AttributeKeyTxHash, common.Bytes2Hex(ctx.TxBytes())),
		sdk.NewAttribute(hmTypes.AttributeKeySideTxResult, sideTxResult.String()),
		sdk.NewAttribute(types.AttributeKeyValidatorID, strconv.FormatUint(msg.GetValId(), 10)),
		sdk.NewAttribute(types.AttributeKeyValidatorNonce, strconv.FormatUint(msg.GetNonce(), 10)),
	))

	return nil
}

func (k *Keeper) applyPolygonEvent(ctx sdk.Context, msg types.PolygonStakingMsg) error {
	// post-handlers apply the transaction voted on at the previous height
	stake, err := k.nextPolygonEvent(ctx, ctx.BlockHeight()-1, msg)
	if err != nil {
		return err
	}

	switch msg := msg.(type) {
	case *types.MsgPolygonValidatorRegister:
		err = k.registerOnPolygon(ctx, &stake, msg)
	case *types.MsgPolygonStakeUpdate:
		err = stakeAfterUpdate(&stake, msg)
	case *types.MsgPolygonSignerUpdate:
		err = k.changePolygonSigner(ctx, &stake, msg)
	case *types.MsgPolygonValidatorExit:
		err = k.exitOnPolygon(ctx, &stake, msg)
	}
	if err != nil {
		return err
	}

	stake.PolygonNonce = msg.GetNonce()

	return errors.Join(
		k.SetValidatorStake(ctx, stake),
		k.refreshVotingPower(ctx, stake),
		k.polygonSequences.Set(ctx, types.PolygonSequence(msg.GetBlockNumber(), msg.GetLogIndex())),
	)
}

// registerOnPolygon queues a new validator for admission. A registration under an ID outside the
// Polygon range, or one Heimdall already knows, is consumed without effect: the staking contract
// must never take over a validator registered on Ethereum.
func (k *Keeper) registerOnPolygon(ctx context.Context, stake *types.ValidatorStake, msg *types.MsgPolygonValidatorRegister) error {
	params, errParams := k.GetNativeStakingParams(ctx)
	known, errKnown := k.DoesValIdExist(ctx, msg.ValId)
	if err := errors.Join(errParams, errKnown); err != nil {
		return err
	}
	if msg.ValId < params.PolygonValidatorIdStart || known {
		k.Logger(ctx).Error("Ignoring a Polygon registration for a validator ID that is not free", hmTypes.LogKeyValidatorID, msg.ValId)
		return nil
	}

	stake.Registration = types.Registration_REGISTRATION_POLYGON

	return k.pendingValidators.Set(ctx, msg.ValId, types.PendingValidator{ValId: msg.ValId, PubKey: msg.SignerPubKey})
}

// changePolygonSigner takes a signer change of a validator registered on Polygon. A validator
// waiting for admission takes the new key at once. For one in the set the change is held until a
// checkpoint whose Polygon stake list gives the new key has been signed with the old one. A key
// already in use, or a change from a validator that is exiting, is consumed without effect.
func (k *Keeper) changePolygonSigner(ctx context.Context, stake *types.ValidatorStake, msg *types.MsgPolygonSignerUpdate) error {
	inUse, errInUse := k.validators.Has(ctx, types.SignerAddress(msg.NewSignerPubKey))
	pending, errPending := k.pendingValidators.Has(ctx, msg.ValId)
	if err := errors.Join(errInUse, errPending); err != nil {
		return err
	}
	if !stake.OnPolygon() || stake.Exiting() || inUse {
		k.Logger(ctx).Error("Ignoring a Polygon signer change", hmTypes.LogKeyValidatorID, msg.ValId, "keyInUse", inUse)
		return nil
	}

	if pending {
		return k.pendingValidators.Set(ctx, msg.ValId, types.PendingValidator{ValId: msg.ValId, PubKey: msg.NewSignerPubKey})
	}

	stake.PendingSignerPubKey, stake.PendingSignerNonce = msg.NewSignerPubKey, msg.Nonce

	return nil
}

// exitOnPolygon takes the exit of a validator registered on Polygon. A validator waiting for
// admission leaves at once. For one in the set the exit is held until a checkpoint whose Polygon
// stake list no longer names it has been signed, which the leaving validator signs too.
func (k *Keeper) exitOnPolygon(ctx context.Context, stake *types.ValidatorStake, msg *types.MsgPolygonValidatorExit) error {
	pending, err := k.pendingValidators.Has(ctx, msg.ValId)
	if err != nil {
		return err
	}
	if !stake.OnPolygon() || stake.Exiting() {
		k.Logger(ctx).Error("Ignoring a Polygon exit", hmTypes.LogKeyValidatorID, msg.ValId)
		return nil
	}

	if pending {
		stake.Exited = true
		return k.pendingValidators.Remove(ctx, msg.ValId)
	}

	stake.PendingExitNonce = msg.Nonce

	return nil
}

// refreshVotingPower sets the validator's voting power from its stake record. A validator that
// has exited on either chain keeps none, and one with no validator record yet has none to set.
func (k *Keeper) refreshVotingPower(ctx context.Context, stake types.ValidatorStake) error {
	signer, err := k.signer.Get(ctx, stake.ValId)
	if err != nil {
		if errors.Is(err, collections.ErrNotFound) {
			return nil
		}
		return err
	}

	validator, err := k.GetValidatorInfo(ctx, signer)
	if err != nil {
		return err
	}

	validator.VotingPower = stake.VotingPower()
	if validator.EndEpoch != 0 || stake.Exited {
		validator.VotingPower = 0
	}

	return k.AddValidator(ctx, validator)
}

// stakeAfterUpdate applies a Polygon stake update to the record. It fails for an update that
// reports more POL landed than Heimdall has recorded as migrated: the Ethereum half of that
// migration has not been read yet, and the update is held until it has.
func stakeAfterUpdate(stake *types.ValidatorStake, msg *types.MsgPolygonStakeUpdate) error {
	if msg.Landed.LT(stake.Landed) {
		return fmt.Errorf("landed POL went down from %s to %s", stake.Landed, msg.Landed)
	}

	stake.PolygonStake, stake.Landed = msg.Stake, msg.Landed

	return stake.Validate()
}
