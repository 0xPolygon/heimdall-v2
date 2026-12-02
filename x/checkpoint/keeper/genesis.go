package keeper

import (
	"context"
	"errors"
	"fmt"

	"github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
)

// InitGenesis sets initial state for checkpoint module
func (k Keeper) InitGenesis(ctx context.Context, data *types.GenesisState) {
	err := k.SetParams(ctx, data.Params)
	if err != nil {
		k.Logger(ctx).Error("Error in setting checkpoint params during init genesis", "error", err)
		panic(err)
	}

	// Set last no-ack
	if data.LastNoAck > 0 {
		err = k.SetLastNoAck(ctx, data.LastNoAck)
		if err != nil {
			k.Logger(ctx).Error("Error in setting last no ack during init genesis", "error", err)
			panic(err)
		}
	}

	// Add finalized checkpoints to the state
	if len(data.Checkpoints) != 0 {
		// check if we are provided all the checkpoints
		if int(data.AckCount) != len(data.Checkpoints) {
			k.Logger(ctx).Error("Incorrect state in state-dump", "ack count", data.AckCount, "checkpoints length", data.Checkpoints)
			panic(err)
		}
		// sort checkpoints before loading to state
		data.Checkpoints = types.SortCheckpoints(data.Checkpoints)
		// load checkpoints to state
		for i, checkpoint := range data.Checkpoints {
			// create the checkpoint message for validation
			msg := types.NewMsgCheckpointBlock(checkpoint.Proposer,
				checkpoint.StartBlock,
				checkpoint.EndBlock,
				checkpoint.RootHash,
				nil, // account root hash is not used to validate checkpoint
				checkpoint.BorChainId)

			if err := msg.ValidateBasic(); err != nil {
				k.Logger(ctx).Error("Error in validating checkpoint message while InitGenesis", "error", err)
				panic(err)
			}
			checkpointIndex := uint64(i) + 1
			checkpoint.Id = checkpointIndex
			if err = k.AddCheckpoint(ctx, checkpoint); err != nil {
				k.Logger(ctx).Error("Error while adding the checkpoint to store",
					"checkpointIndex", checkpointIndex,
					"checkpoint", checkpoint.String(),
					"error", err)
			}
		}
	}

	// add checkpoint in the buffer
	if data.BufferedCheckpoint != nil {
		if err := k.SetCheckpointBuffer(ctx, *data.BufferedCheckpoint); err != nil {
			k.Logger(ctx).Error("Error while setting the checkpoint in buffer", "error", err)
		}
	}

	// set initial ack count
	err = k.UpdateAckCountWithValue(ctx, data.AckCount)
	if err != nil {
		k.Logger(ctx).Error("Error in updating the ack count value in store", "error", err)
		panic(err)
	}

	// set checkpoint signatures
	if len(data.CheckpointSignatures.Signatures) > 0 {
		for _, s := range data.CheckpointSignatures.Signatures {
			if err = address.VerifyAddressFormat(s.ValidatorAddress); err != nil {
				k.Logger(ctx).Error("Error in validating checkpoint signature address", "error", err)
				panic(err)
			}

			if len(s.Signature) == 0 {
				panic("checkpoint signature cannot be empty")
			}
		}
		if err = k.SetCheckpointSignatures(ctx, data.CheckpointSignatures); err != nil {
			k.Logger(ctx).Error("Error in setting checkpoint signatures", "error", err)
			panic(err)
		}
	} else {
		// if checkpoint signatures are empty, set it to nil
		if err = k.SetCheckpointSignatures(ctx, types.CheckpointSignatures{Signatures: make([]types.CheckpointSignature, 0)}); err != nil {
			k.Logger(ctx).Error("Error in setting checkpoint signatures", "error", err)
			panic(err)
		}
	}

	// set checkpoint signatures txHash
	if data.CheckpointSignaturesTxhash != "" {
		if err = k.SetCheckpointSignaturesTxHash(ctx, data.CheckpointSignaturesTxhash); err != nil {
			k.Logger(ctx).Error("Error in setting checkpoint signatures txHash", "error", err)
			panic(err)
		}
	} else {
		// if checkpoint signatures txHash are empty, set it to nil
		if err = k.SetCheckpointSignaturesTxHash(ctx, ""); err != nil {
			k.Logger(ctx).Error("Error in setting checkpoint signatures txHash", "error", err)
			panic(err)
		}
	}

	k.importNativeStaking(ctx, data)
}

// importNativeStaking restores the signed checkpoints and the Polygon stake list Ethereum holds.
func (k Keeper) importNativeStaking(ctx context.Context, data *types.GenesisState) {
	var errs []error
	for _, signed := range data.SignedCheckpoints {
		errs = append(errs, k.signedCheckpoints.Set(ctx, signedCheckpointKey(signed), signed))
	}
	if data.AcceptedStakeList != nil {
		errs = append(errs, k.acceptedStakeList.Set(ctx, *data.AcceptedStakeList))
	}

	if err := errors.Join(errs...); err != nil {
		panic(fmt.Errorf("error importing native staking while initializing checkpoint genesis: %w", err))
	}
}

// exportNativeStaking fills in the signed checkpoints and the Polygon stake list Ethereum holds.
func (k Keeper) exportNativeStaking(ctx context.Context, data *types.GenesisState) {
	var errSigned, errAccepted error
	data.SignedCheckpoints, errSigned = k.GetSignedCheckpoints(ctx)
	data.AcceptedStakeList, errAccepted = k.GetAcceptedStakeList(ctx)

	if err := errors.Join(errSigned, errAccepted); err != nil {
		panic(fmt.Errorf("error exporting native staking: %w", err))
	}
}

// ExportGenesis returns a GenesisState for a given context and keeper of
// checkpoint module
func (k Keeper) ExportGenesis(ctx sdk.Context) *types.GenesisState {
	params, err := k.GetParams(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting checkpoint params in export genesis call", "error", err)
		return nil
	}

	checkpoints, err := k.GetCheckpoints(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting checkpoints in export genesis call", "error", err)
		return nil
	}

	bufferedCheckpoint, _ := k.GetCheckpointFromBuffer(ctx)
	lastNoAck, err := k.GetLastNoAck(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting last no ack in export genesis call", "error", err)
		return nil
	}

	ackCount, err := k.GetAckCount(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting ack count in export genesis call", "error", err)
		return nil
	}

	checkpointSignatures, err := k.GetCheckpointSignatures(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting checkpoint signatures in export genesis call", "error", err)
		return nil
	}

	checkpointSignaturesTxHash, err := k.GetCheckpointSignaturesTxHash(ctx)
	if err != nil {
		k.Logger(ctx).Error("Error in getting checkpoint signatures txHash in export genesis call", "error", err)
		return nil
	}

	data := &types.GenesisState{
		Params:                     params,
		BufferedCheckpoint:         &bufferedCheckpoint,
		LastNoAck:                  lastNoAck,
		AckCount:                   ackCount,
		Checkpoints:                types.SortCheckpoints(checkpoints),
		CheckpointSignatures:       checkpointSignatures,
		CheckpointSignaturesTxhash: checkpointSignaturesTxHash,
	}
	k.exportNativeStaking(ctx, data)

	return data
}
