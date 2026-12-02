package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
	"github.com/0xPolygon/heimdall-v2/contracts/stakinginfo"
	"github.com/0xPolygon/heimdall-v2/helper"
	stakingTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const (
	polygonStakingTask = "sendPolygonStakingEventToHeimdall"

	infoMsgPolygonEventApplied = "StakingProcessor: heimdall already applied the Polygon staking event, ending task"
	errMsgFetchPolygonNonce    = "StakingProcessor: failed to fetch the validator's Polygon nonce"
)

// sendPolygonStakingEventToHeimdall relays one event of Polygon's staking contract. Heimdall
// applies a validator's events one Polygon nonce at a time, so an event waits for the ones before
// it, and the task ends once Heimdall's nonce for the validator has reached the event's.
func (sp *StakingProcessor) sendPolygonStakingEventToHeimdall(ctx context.Context, eventName string, logBytes string) (err error) {
	vLog := types.Log{}
	if err := json.Unmarshal([]byte(logBytes), &vLog); err != nil {
		sp.Logger.Error(errMsgUnmarshallingEvent, "error", err)
		return err
	}

	address, err := helper.GetAddressString()
	if err != nil {
		return fmt.Errorf("%s: %w", errMsgConvertingAddress, err)
	}

	msg, err := polygonStakingMsg(sp.polygonStakingAbi, eventName, &vLog, address)
	if err != nil {
		sp.Logger.Error(errMsgParsingEvent, "name", eventName, "error", err)
		return err
	}

	defer retryEventFailure(ctx, &err)

	applied, err := util.GetPolygonNonce(ctx, msg.GetValId(), sp.cliCtx.Codec)
	if err != nil {
		sp.Logger.Error(errMsgFetchPolygonNonce, "validatorId", msg.GetValId(), "error", err)
		return err
	}

	nonce := msg.GetNonce()
	if nonce <= applied {
		sp.Logger.Info(infoMsgPolygonEventApplied, "event", eventName, "validatorId", msg.GetValId(), "nonce", nonce, "txHash", vLog.TxHash.String())
		return nil
	}
	if nonce != applied+1 {
		sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringNonceOutOfOrder, eventName), "validatorId", msg.GetValId(), "nonce", nonce, "applied", applied)
		return sp.retryOutOfOrderNonce(ctx, nonce-applied)
	}

	sp.Logger.Info(helper.LogReceivedTaskToSend(eventName), "validatorId", msg.GetValId(), "nonce", nonce, "txHash", vLog.TxHash.String(), "logIndex", uint64(vLog.Index), "blockNumber", vLog.BlockNumber)

	return sp.broadcastStakeEvent(ctx, msg, msg)
}

// polygonStakingMsg builds the message that relays the given log of Polygon's staking contract.
// A validator ID or nonce beyond 64 bits is cut short here, and Heimdall refuses the message when
// it compares it with the event.
func polygonStakingMsg(stakingAbi *abi.ABI, eventName string, vLog *types.Log, from string) (stakingTypes.PolygonStakingMsg, error) {
	txHash, logIndex, block := vLog.TxHash.Bytes(), uint64(vLog.Index), vLog.BlockNumber

	switch eventName {
	case helper.ValidatorRegisteredEvent:
		event, err := helper.UnpackLogAs[polygonstaking.PolygonstakingValidatorRegistered](stakingAbi, eventName, vLog)
		if err != nil {
			return nil, err
		}
		return stakingTypes.NewMsgPolygonValidatorRegister(from, event.ValidatorId.Uint64(), util.AppendPrefix(event.SignerPubkey), txHash, logIndex, block, event.Nonce.Uint64()), nil
	case helper.SignerUpdatedEvent:
		event, err := helper.UnpackLogAs[polygonstaking.PolygonstakingSignerUpdated](stakingAbi, eventName, vLog)
		if err != nil {
			return nil, err
		}
		return stakingTypes.NewMsgPolygonSignerUpdate(from, event.ValidatorId.Uint64(), util.AppendPrefix(event.SignerPubkey), txHash, logIndex, block, event.Nonce.Uint64()), nil
	case helper.ValidatorExitedEvent:
		event, err := helper.UnpackLogAs[polygonstaking.PolygonstakingValidatorExited](stakingAbi, eventName, vLog)
		if err != nil {
			return nil, err
		}
		return stakingTypes.NewMsgPolygonValidatorExit(from, event.ValidatorId.Uint64(), txHash, logIndex, block, event.Nonce.Uint64()), nil
	case helper.StakeUpdateEvent:
		event, err := helper.UnpackLogAs[polygonstaking.PolygonstakingStakeUpdate](stakingAbi, eventName, vLog)
		if err != nil {
			return nil, err
		}
		return stakingTypes.NewMsgPolygonStakeUpdate(from, event.ValidatorId.Uint64(), math.NewIntFromBigInt(event.Stake), math.NewIntFromBigInt(event.Landed), txHash, logIndex, block, event.Nonce.Uint64()), nil
	}

	return nil, fmt.Errorf("no message relays the Polygon staking event %s", eventName)
}

// stakeUpdateMsg builds the message that relays an Ethereum stake update: a MsgStakeMigration when
// EventsHub logged a migration beside it in the same transaction, and a MsgStakeUpdate otherwise.
// Heimdall refuses either message for the other kind of update.
func (sp *StakingProcessor) stakeUpdateMsg(ctx context.Context, from string, event *stakinginfo.StakinginfoStakeUpdate, vLog *types.Log) (sdk.Msg, error) {
	valID, nonce, newAmount := event.ValidatorId.Uint64(), event.Nonce.Uint64(), math.NewIntFromBigInt(event.NewAmount)

	migrations, err := sp.stakeMigrations(ctx, vLog.TxHash, valID, nonce)
	if err != nil {
		return nil, err
	}
	if len(migrations) == 0 {
		msg, err := stakingTypes.NewMsgStakeUpdate(from, valID, newAmount, vLog.TxHash.Bytes(), uint64(vLog.Index), vLog.BlockNumber, nonce)
		if err != nil {
			return nil, err
		}
		return msg, nil
	}

	// Heimdall takes exactly one migration beside a stake update, and refuses this message for more.
	migration := migrations[0]

	return stakingTypes.NewMsgStakeMigration(
		from, valID, newAmount, math.NewIntFromBigInt(migration.Amount), migration.Validator,
		vLog.TxHash.Bytes(), uint64(vLog.Index), migration.LogIndex, vLog.BlockNumber, nonce,
	), nil
}

// stakeMigrations returns the migration events beside the validator's stake update in the given
// Ethereum transaction. A network with no EventsHub has none.
func (sp *StakingProcessor) stakeMigrations(ctx context.Context, txHash common.Hash, valID, nonce uint64) ([]helper.StakeMigration, error) {
	if helper.GetEventsHubAddress() == "" {
		return nil, nil
	}

	receipt, err := sp.receiptOf(ctx, txHash)
	if err != nil {
		return nil, err
	}
	if receipt == nil {
		return nil, errors.New("no receipt for the stake update's transaction")
	}

	return helper.FindStakeMigrations(sp.contractCaller, receipt, valID, nonce), nil
}

// nativeStakingPayload is eventPayload for the messages that relay native staking events.
func nativeStakingPayload(msg sdk.Msg) (proto.Message, bool) {
	switch msg := msg.(type) {
	case *stakingTypes.MsgStakeMigration:
		cloned := *msg
		cloned.From = ""
		return &cloned, true
	case *stakingTypes.MsgPolygonValidatorRegister:
		cloned := *msg
		cloned.From = ""
		return &cloned, true
	case *stakingTypes.MsgPolygonStakeUpdate:
		cloned := *msg
		cloned.From = ""
		return &cloned, true
	case *stakingTypes.MsgPolygonSignerUpdate:
		cloned := *msg
		cloned.From = ""
		return &cloned, true
	case *stakingTypes.MsgPolygonValidatorExit:
		cloned := *msg
		cloned.From = ""
		return &cloned, true
	default:
		return nil, false
	}
}
