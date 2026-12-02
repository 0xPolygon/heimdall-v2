package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"google.golang.org/grpc/codes"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/contracts/stakinginfo"
	"github.com/0xPolygon/heimdall-v2/helper"
	stakingTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const (
	// Error messages
	errMsgUnmarshallingEvent  = "StakingProcessor: error while unmarshalling event from rootChain"
	errMsgParsingEvent        = "StakingProcessor: error while parsing event"
	errMsgValidatingNonce     = "StakingProcessor: error while validating nonce for the validator"
	errMsgCreatingMsg         = "StakingProcessor: error while creating new message"
	errMsgConvertingAddress   = "StakingProcessor: error converting address to string"
	errMsgCheckingOldTx       = "StakingProcessor: error while checking if tx is old"
	errMsgInvalidSignerPubkey = "StakingProcessor: invalid signer pubkey"
	errMsgFetchValidatorNonce = "StakingProcessor: failed to fetch validator nonce and height data from API"
	errMsgNonceNotInOrder     = "StakingProcessor: nonce for the given event not in order"
	errMsgCheckExitOnL1       = "StakingProcessor: failed to check the validator status on L1"

	// Info messages
	infoMsgIgnoringAlreadyProcessed = "StakingProcessor: ignoring task to send %s to heimdall as already processed"
	infoMsgIgnoringNonceOutOfOrder  = "StakingProcessor: ignoring task to send %s to heimdall as nonce is out of order"
	infoMsgAccountDoesNotExist      = "StakingProcessor: heimdall account doesn't exist. Retrying validator-join after 10 seconds"
	infoMsgNonceAlreadyUsed         = "StakingProcessor: heimdall already applied the event's nonce, ending task"
	infoMsgDroppingExitedValidator  = "StakingProcessor: dropping task as heimdall has no record of the validator and it has started exiting on L1"

	// Other messages
	msgNonceOutOfOrder     = "StakingProcessor: nonce out of order"
	msgAccountDoesNotExist = "StakingProcessor: account doesn't exist"
)

// StakingProcessor - process staking related events
type StakingProcessor struct {
	BaseProcessor
	stakingInfoAbi    *abi.ABI
	polygonStakingAbi *abi.ABI

	// receiptOf fetches an Ethereum transaction's receipt.
	receiptOf func(ctx context.Context, txHash common.Hash) (*types.Receipt, error)
}

// NewStakingProcessor adds the abi to staking processor
func NewStakingProcessor(stakingInfoAbi *abi.ABI) *StakingProcessor {
	return &StakingProcessor{
		stakingInfoAbi: stakingInfoAbi,
	}
}

// Start starts new block subscription
func (sp *StakingProcessor) Start() error {
	sp.Logger.Info("StakingProcessor: starting")
	return nil
}

// RegisterTasks - Registers staking tasks with machinery
func (sp *StakingProcessor) RegisterTasks() {
	sp.Logger.Info("StakingProcessor: registering staking related tasks")

	if err := sp.queueConnector.Server.RegisterTask("sendValidatorJoinToHeimdall", sp.sendValidatorJoinToHeimdall); err != nil {
		sp.Logger.Error("StakingProcessor | RegisterTasks | sendValidatorJoinToHeimdall", "error", err)
	}

	if err := sp.queueConnector.Server.RegisterTask("sendUnstakeInitToHeimdall", sp.sendUnstakeInitToHeimdall); err != nil {
		sp.Logger.Error("StakingProcessor | RegisterTasks | sendUnstakeInitToHeimdall", "error", err)
	}

	if err := sp.queueConnector.Server.RegisterTask("sendStakeUpdateToHeimdall", sp.sendStakeUpdateToHeimdall); err != nil {
		sp.Logger.Error("StakingProcessor | RegisterTasks | sendStakeUpdateToHeimdall", "error", err)
	}

	if err := sp.queueConnector.Server.RegisterTask("sendSignerChangeToHeimdall", sp.sendSignerChangeToHeimdall); err != nil {
		sp.Logger.Error("StakingProcessor | RegisterTasks | sendSignerChangeToHeimdall", "error", err)
	}

	if err := sp.queueConnector.Server.RegisterTask(polygonStakingTask, sp.sendPolygonStakingEventToHeimdall); err != nil {
		sp.Logger.Error("StakingProcessor | RegisterTasks | "+polygonStakingTask, "error", err)
	}
}

func (sp *StakingProcessor) sendValidatorJoinToHeimdall(ctx context.Context, eventName string, logBytes string) (err error) {
	vLog := types.Log{}
	if err := json.Unmarshal([]byte(logBytes), &vLog); err != nil {
		sp.Logger.Error(errMsgUnmarshallingEvent, "error", err)
		return err
	}

	event := new(stakinginfo.StakinginfoStaked)
	if err = helper.UnpackLog(sp.stakingInfoAbi, event, eventName, &vLog); err != nil {
		sp.Logger.Error(errMsgParsingEvent, "name", eventName, "error", err)
		return err
	} else {
		defer retryEventFailure(ctx, &err)
		signerPubKey := event.SignerPubkey
		if len(signerPubKey) == 64 {
			signerPubKey = util.AppendPrefix(signerPubKey)
		}
		isOld, err := sp.isOldTx(sp.cliCtx, vLog.TxHash.String(), uint64(vLog.Index), util.StakingEvent, event)
		if err != nil {
			return err
		}
		if isOld {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringAlreadyProcessed, "validatorJoin"),
				"event", eventName,
				"validatorID", event.ValidatorId,
				"activationEpoch", event.ActivationEpoch,
				"nonce", event.Nonce,
				"amount", event.Amount,
				"totalAmount", event.Total,
				"SignerPubkey", common.Bytes2Hex(signerPubKey),
				"txHash", vLog.TxHash.String(),
				"logIndex", uint64(vLog.Index),
				"blockNumber", vLog.BlockNumber,
			)
			return nil
		}

		if ready, err := sp.signerAccountReady(ctx, eventName, event, vLog.TxHash.String()); !ready {
			return err
		}

		sp.Logger.Info(
			helper.LogReceivedTaskToSend("validatorJoin"),
			"event", eventName,
			"validatorID", event.ValidatorId,
			"activationEpoch", event.ActivationEpoch,
			"nonce", event.Nonce,
			"amount", event.Amount,
			"totalAmount", event.Total,
			"SignerPubkey", common.Bytes2Hex(signerPubKey),
			"txHash", vLog.TxHash.String(),
			"logIndex", uint64(vLog.Index),
			"blockNumber", vLog.BlockNumber,
		)

		address, err := helper.GetAddressString()
		if err != nil {
			return fmt.Errorf("%s: %w", errMsgConvertingAddress, err)
		}

		// msg validator join
		msg, err := stakingTypes.NewMsgValidatorJoin(
			address,
			event.ValidatorId.Uint64(),
			event.ActivationEpoch.Uint64(),
			math.NewIntFromBigInt(event.Amount),
			&secp256k1.PubKey{Key: signerPubKey},
			vLog.TxHash.Bytes(),
			uint64(vLog.Index),
			vLog.BlockNumber,
			event.Nonce.Uint64(),
		)
		if err != nil {
			sp.Logger.Error(errMsgCreatingMsg, "error", err)
			return err
		}

		return sp.broadcastStakeEvent(ctx, msg, event)
	}
}

func (sp *StakingProcessor) sendUnstakeInitToHeimdall(ctx context.Context, eventName string, logBytes string) (err error) {
	vLog := types.Log{}
	if err := json.Unmarshal([]byte(logBytes), &vLog); err != nil {
		sp.Logger.Error(errMsgUnmarshallingEvent, "error", err)
		return err
	}

	event := new(stakinginfo.StakinginfoUnstakeInit)
	if err = helper.UnpackLog(sp.stakingInfoAbi, event, eventName, &vLog); err != nil {
		sp.Logger.Error(errMsgParsingEvent, "name", eventName, "error", err)
		return err
	} else {
		defer retryEventFailure(ctx, &err)
		isOld, err := sp.isOldTx(sp.cliCtx, vLog.TxHash.String(), uint64(vLog.Index), util.StakingEvent, event)
		if err != nil {
			return err
		}
		if isOld {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringAlreadyProcessed, "unStakeInit"),
				"event", eventName,
				"validator", event.User,
				"validatorID", event.ValidatorId,
				"nonce", event.Nonce,
				"deactivationEpoch", event.DeactivationEpoch,
				"amount", event.Amount,
				"txHash", vLog.TxHash.String(),
				"logIndex", uint64(vLog.Index),
				"blockNumber", vLog.BlockNumber,
			)
			return nil
		}

		validNonce, nonceDelay, err := sp.checkValidNonce(event.ValidatorId.Uint64(), event.Nonce.Uint64())
		if err != nil {
			sp.Logger.Error(errMsgValidatingNonce, "error", err)
			return err
		}

		if !validNonce {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringNonceOutOfOrder, "unStakeInit"))
			return sp.retryOutOfOrderNonce(ctx, nonceDelay)
		}

		sp.Logger.Info(
			helper.LogReceivedTaskToSend("unStakeInit"),
			"event", eventName,
			"validator", event.User,
			"validatorID", event.ValidatorId,
			"nonce", event.Nonce,
			"deactivationEpoch", event.DeactivationEpoch,
			"amount", event.Amount,
			"txHash", vLog.TxHash.String(),
			"logIndex", uint64(vLog.Index),
			"blockNumber", vLog.BlockNumber,
		)

		address, err := helper.GetAddressString()
		if err != nil {
			return fmt.Errorf("%s: %w", errMsgConvertingAddress, err)
		}

		// msg validator exit
		msg, err := stakingTypes.NewMsgValidatorExit(
			address,
			event.ValidatorId.Uint64(),
			event.DeactivationEpoch.Uint64(),
			vLog.TxHash.Bytes(),
			uint64(vLog.Index),
			vLog.BlockNumber,
			event.Nonce.Uint64(),
		)
		if err != nil {
			sp.Logger.Error(errMsgCreatingMsg, "error", err)
			return err

		}

		return sp.broadcastStakeEvent(ctx, msg, event)
	}
}

func (sp *StakingProcessor) sendStakeUpdateToHeimdall(ctx context.Context, eventName string, logBytes string) (err error) {
	vLog := types.Log{}
	if err := json.Unmarshal([]byte(logBytes), &vLog); err != nil {
		sp.Logger.Error(errMsgUnmarshallingEvent, "error", err)
		return err
	}

	event := new(stakinginfo.StakinginfoStakeUpdate)
	if err = helper.UnpackLog(sp.stakingInfoAbi, event, eventName, &vLog); err != nil {
		sp.Logger.Error(errMsgParsingEvent, "name", eventName, "error", err)
		return err
	} else {
		defer retryEventFailure(ctx, &err)
		isOld, err := sp.isOldTx(sp.cliCtx, vLog.TxHash.String(), uint64(vLog.Index), util.StakingEvent, event)
		if err != nil {
			return err
		}
		if isOld {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringAlreadyProcessed, "stakeUpdate"),
				"event", eventName,
				"validatorID", event.ValidatorId,
				"nonce", event.Nonce,
				"newAmount", event.NewAmount,
				"txHash", vLog.TxHash.String(),
				"logIndex", uint64(vLog.Index),
				"blockNumber", vLog.BlockNumber,
			)
			return nil
		}

		validNonce, nonceDelay, err := sp.checkValidNonce(event.ValidatorId.Uint64(), event.Nonce.Uint64())
		if err != nil {
			sp.Logger.Error(errMsgValidatingNonce, "error", err)
			return err
		}

		if !validNonce {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringNonceOutOfOrder, "stakeUpdate"))
			return sp.retryOutOfOrderNonce(ctx, nonceDelay)
		}

		sp.Logger.Info(
			helper.LogReceivedTaskToSend("stake-update"),
			"event", eventName,
			"validatorID", event.ValidatorId,
			"nonce", event.Nonce,
			"newAmount", event.NewAmount,
			"txHash", vLog.TxHash.String(),
			"logIndex", uint64(vLog.Index),
			"blockNumber", vLog.BlockNumber,
		)

		address, err := helper.GetAddressString()
		if err != nil {
			return fmt.Errorf("%s: %w", errMsgConvertingAddress, err)
		}

		msg, err := sp.stakeUpdateMsg(ctx, address, event, &vLog)
		if err != nil {
			sp.Logger.Error(errMsgCreatingMsg, "error", err)
			return err
		}

		return sp.broadcastStakeEvent(ctx, msg, event)
	}
}

func (sp *StakingProcessor) sendSignerChangeToHeimdall(ctx context.Context, eventName string, logBytes string) (err error) {
	vLog := types.Log{}
	if err := json.Unmarshal([]byte(logBytes), &vLog); err != nil {
		sp.Logger.Error(errMsgUnmarshallingEvent, "error", err)
		return err
	}

	event := new(stakinginfo.StakinginfoSignerChange)
	if err = helper.UnpackLog(sp.stakingInfoAbi, event, eventName, &vLog); err != nil {
		sp.Logger.Error(errMsgParsingEvent, "name", eventName, "error", err)
		return err
	} else {
		defer retryEventFailure(ctx, &err)
		newSignerPubKey := event.SignerPubkey
		if len(newSignerPubKey) == 64 {
			newSignerPubKey = util.AppendPrefix(newSignerPubKey)
		}

		if !helper.IsPubKeyFirstByteValid(newSignerPubKey) {
			sp.Logger.Error(errMsgInvalidSignerPubkey, "event", eventName, "newSignerPubKey", newSignerPubKey)
			return errors.New(errMsgInvalidSignerPubkey)
		}

		if isOld, err := sp.isOldTx(sp.cliCtx, vLog.TxHash.String(), uint64(vLog.Index), util.StakingEvent, event); isOld {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringAlreadyProcessed, "signerChange"),
				"event", eventName,
				"validatorID", event.ValidatorId,
				"nonce", event.Nonce,
				"NewSignerPubkey", common.Bytes2Hex(newSignerPubKey),
				"oldSigner", event.OldSigner.Hex(),
				"newSigner", event.NewSigner.Hex(),
				"txHash", vLog.TxHash.String(),
				"logIndex", uint64(vLog.Index),
				"blockNumber", vLog.BlockNumber,
			)
			return nil
		} else if err != nil {
			sp.Logger.Error(errMsgCheckingOldTx, "error", err)
			return err
		}

		validNonce, nonceDelay, err := sp.checkValidNonce(event.ValidatorId.Uint64(), event.Nonce.Uint64())
		if err != nil {
			sp.Logger.Error(errMsgValidatingNonce, "error", err)
			return err
		}

		if !validNonce {
			sp.Logger.Info(fmt.Sprintf(infoMsgIgnoringNonceOutOfOrder, "signerChange"))
			return sp.retryOutOfOrderNonce(ctx, nonceDelay)
		}

		sp.Logger.Info(
			helper.LogReceivedTaskToSend("signer-change"),
			"event", eventName,
			"validatorID", event.ValidatorId,
			"nonce", event.Nonce,
			"NewSignerPubkey", common.Bytes2Hex(newSignerPubKey),
			"oldSigner", event.OldSigner.Hex(),
			"newSigner", event.NewSigner.Hex(),
			"txHash", vLog.TxHash.String(),
			"logIndex", uint64(vLog.Index),
			"blockNumber", vLog.BlockNumber,
		)

		address, err := helper.GetAddressString()
		if err != nil {
			return fmt.Errorf("%s: %w", errMsgConvertingAddress, err)
		}

		// signer change
		msg, err := stakingTypes.NewMsgSignerUpdate(
			address,
			event.ValidatorId.Uint64(),
			newSignerPubKey,
			vLog.TxHash.Bytes(),
			uint64(vLog.Index),
			vLog.BlockNumber,
			event.Nonce.Uint64(),
		)
		if err != nil {
			sp.Logger.Error(errMsgCreatingMsg, "error", err)
			return err
		}

		return sp.broadcastStakeEvent(ctx, msg, event)
	}
}

// isValidatorNotFound reports whether err is heimdall's "not found" answer for a validator, as opposed
// to any other 404 such as a wrong REST route or a proxy in front of the node.
func isValidatorNotFound(err error) bool {
	var apiErr *helper.APIStatusError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		return false
	}
	var body struct {
		Code int `json:"code"`
	}
	return json.Unmarshal([]byte(apiErr.Body), &body) == nil && body.Code == int(codes.NotFound)
}

// checkValidNonce reports whether txNonce is the validator's next nonce, otherwise how many nonces
// heimdall still has to apply first (capped at 10). A gap of 0 means heimdall already used txNonce.
// A validator heimdall has no record of is not retried once it has started exiting on L1: the side
// handler votes against events for unknown validators, so the task could never succeed.
func (sp *StakingProcessor) checkValidNonce(validatorId uint64, txNonce uint64) (bool, uint64, error) {
	currentNonce, err := util.GetValidatorNonce(validatorId, sp.cliCtx.Codec)
	if isValidatorNotFound(err) {
		exited, exitErr := sp.hasExitedOnMainChain(new(big.Int).SetUint64(validatorId))
		if exitErr != nil {
			sp.Logger.Error(errMsgCheckExitOnL1, "validatorID", validatorId, "error", exitErr)
		}
		if exited {
			sp.Logger.Info(infoMsgDroppingExitedValidator, "validatorID", validatorId, "txNonce", txNonce)
			return false, 0, nil
		}
	}
	if err != nil {
		sp.Logger.Error(errMsgFetchValidatorNonce, "validatorId", validatorId)
		return false, 0, err
	}

	if txNonce <= currentNonce {
		sp.Logger.Info(infoMsgNonceAlreadyUsed, "validatorId", validatorId, "currentNonce", currentNonce, "txNonce", txNonce)
		return false, 0, nil
	}

	if txNonce != currentNonce+1 {
		gap := min(txNonce-currentNonce, 10)
		sp.Logger.Error(errMsgNonceNotInOrder, "validatorId", validatorId, "currentNonce", currentNonce, "txNonce", txNonce, "delay", gap*uint64(util.StakeNonceRetryDelay))
		return false, gap, nil
	}

	return true, 0, nil
}
