package keeper

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics/api"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

var (
	polygonRegisterMethod     = sdk.MsgTypeURL(&types.MsgPolygonValidatorRegister{})
	polygonStakeUpdateMethod  = sdk.MsgTypeURL(&types.MsgPolygonStakeUpdate{})
	polygonSignerUpdateMethod = sdk.MsgTypeURL(&types.MsgPolygonSignerUpdate{})
	polygonExitMethod         = sdk.MsgTypeURL(&types.MsgPolygonValidatorExit{})
)

// SideHandlePolygonStakingMsg votes on a message that relays an event of the Polygon staking
// contract. It votes YES when this node's Bor has the event exactly as relayed, in a block a
// milestone has finalized, and the event is the validator's next one by Polygon nonce. What the
// event changes is decided in the post-handler.
func (s *sideMsgServer) SideHandlePolygonStakingMsg(ctx sdk.Context, msgI sdk.Msg) sidetxs.Vote {
	var err error
	defer recordStakeMetric(api.SideHandlePolygonStakingMethod, api.SideType, time.Now(), &err)

	if err = s.verifyPolygonMsg(ctx, msgI); err != nil {
		s.k.Logger(ctx).Error("Polygon staking event is not valid", "msg", sdk.MsgTypeURL(msgI), hmTypes.LogKeyError, err)
		return sidetxs.Vote_VOTE_NO
	}

	return sidetxs.Vote_VOTE_YES
}

func (s *sideMsgServer) verifyPolygonMsg(ctx sdk.Context, msgI sdk.Msg) error {
	msg, ok := msgI.(types.PolygonStakingMsg)
	if !ok {
		return errors.New(helper.ErrTypeMismatch("PolygonStakingMsg"))
	}

	stake, err := s.k.nextPolygonEvent(ctx, ctx.BlockHeight(), msg)
	if err != nil {
		return err
	}

	// A stake update Heimdall cannot apply yet is refused before Bor is asked about it: it is
	// relayed again until the Ethereum half of its migration has been read.
	if update, ok := msg.(*types.MsgPolygonStakeUpdate); ok {
		if err := stakeAfterUpdate(&stake, update); err != nil {
			return err
		}
	}

	milestone, err := s.k.milestoneKeeper.GetLastMilestone(ctx)
	if err != nil {
		return err
	}
	if msg.GetBlockNumber() > milestone.EndBlock {
		return fmt.Errorf("bor block %d is past the last milestone's end block %d", msg.GetBlockNumber(), milestone.EndBlock)
	}

	receipt := helper.FetchAndValidateBorReceipt(ctx, s.k.contractCaller, msg.GetTxHash(), msg.GetBlockNumber(), s.k.Logger(ctx))
	if receipt == nil {
		return errors.New("no valid bor receipt for the event")
	}

	return s.matchPolygonEvent(msg, receipt)
}

// matchPolygonEvent checks the message field by field against the log it names in the receipt.
func (s *sideMsgServer) matchPolygonEvent(msg types.PolygonStakingMsg, receipt *ethTypes.Receipt) error {
	caller, contract, logIndex := s.k.contractCaller, helper.GetPolygonStakingAddress(), msg.GetLogIndex()

	switch msg := msg.(type) {
	case *types.MsgPolygonValidatorRegister:
		event, err := caller.DecodePolygonValidatorRegisteredEvent(contract, receipt, logIndex)
		return matchEvent(event, err, func(e *polygonstaking.PolygonstakingValidatorRegistered) bool {
			return sameEvent(msg, e.ValidatorId, e.Nonce) && matchSigner(msg.SignerPubKey, e.SignerPubkey, e.Signer)
		})
	case *types.MsgPolygonSignerUpdate:
		event, err := caller.DecodePolygonSignerUpdatedEvent(contract, receipt, logIndex)
		return matchEvent(event, err, func(e *polygonstaking.PolygonstakingSignerUpdated) bool {
			return sameEvent(msg, e.ValidatorId, e.Nonce) && matchSigner(msg.NewSignerPubKey, e.SignerPubkey, e.NewSigner)
		})
	case *types.MsgPolygonValidatorExit:
		event, err := caller.DecodePolygonValidatorExitedEvent(contract, receipt, logIndex)
		return matchEvent(event, err, func(e *polygonstaking.PolygonstakingValidatorExited) bool {
			return sameEvent(msg, e.ValidatorId, e.Nonce)
		})
	case *types.MsgPolygonStakeUpdate:
		event, err := caller.DecodePolygonStakeUpdateEvent(contract, receipt, logIndex)
		return matchEvent(event, err, func(e *polygonstaking.PolygonstakingStakeUpdate) bool {
			return sameEvent(msg, e.ValidatorId, e.Nonce) && e.Stake.Cmp(msg.Stake.BigInt()) == 0 && e.Landed.Cmp(msg.Landed.BigInt()) == 0
		})
	default:
		return errors.New(helper.ErrTypeMismatch("PolygonStakingMsg"))
	}
}

// matchEvent fails when the event could not be decoded or does not match the message.
func matchEvent[E any](event *E, err error, matches func(*E) bool) error {
	if err != nil {
		return err
	}
	if !matches(event) {
		return errors.New("message does not match the event in the bor receipt")
	}

	return nil
}

func sameEvent(msg types.PolygonStakingMsg, valID, nonce *big.Int) bool {
	return eventIs(msg.GetValId(), msg.GetNonce(), valID, nonce)
}

// eventIs reports whether an event's validator ID and nonce are the given ones.
func eventIs(valID, nonce uint64, eventValID, eventNonce *big.Int) bool {
	return eventValID.IsUint64() && eventValID.Uint64() == valID && eventNonce.IsUint64() && eventNonce.Uint64() == nonce
}

// matchSigner checks the message's public key against the event's 64-byte key and signer address.
func matchSigner(pubKey, eventPubKey []byte, eventSigner common.Address) bool {
	return bytes.Equal(pubKey[1:], eventPubKey) &&
		eventSigner != (common.Address{}) &&
		common.HexToAddress(types.SignerAddress(pubKey)) == eventSigner
}
