package keeper

import (
	"bytes"
	"context"
	"errors"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// CheckpointSignBytes returns the bytes validators sign for a checkpoint transaction in the
// block at txHeight. From the native staking fork they end with the hash of the Polygon stake
// list as of the end of the block before, which every validator reads from committed state when
// it votes, and which the next block finds again when it applies the vote.
func (k *Keeper) CheckpointSignBytes(ctx context.Context, txHeight int64, msg *types.MsgCheckpoint) ([]byte, error) {
	signBytes := msg.GetSideSignBytes()
	if !helper.IsNativeStaking(txHeight) {
		return signBytes, nil
	}

	list, err := k.stakeKeeper.StakeListAt(ctx, uint64(txHeight-1))
	if err != nil {
		return nil, err
	}

	return signBytesWithList(msg, list), nil
}

func signBytesWithList(msg *types.MsgCheckpoint, list stakeTypes.StakeList) []byte {
	return append(msg.GetSideSignBytes(), list.Hash()...)
}

// GetAcceptedStakeList returns the Polygon stake list of the last checkpoint Ethereum accepted,
// or nil while it has not accepted one that carries a list and still counts its ledger alone.
func (k *Keeper) GetAcceptedStakeList(ctx context.Context) (*stakeTypes.StakeList, error) {
	list, err := k.acceptedStakeList.Get(ctx)
	if errors.Is(err, collections.ErrNotFound) {
		return nil, nil //nolint:nilnil // none accepted yet is not an error
	}
	if err != nil {
		return nil, err
	}

	return &list, nil
}

// GetSignedCheckpoints returns the checkpoints signed since the native staking fork that
// Ethereum has not accepted yet.
func (k *Keeper) GetSignedCheckpoints(ctx context.Context) ([]types.SignedCheckpoint, error) {
	var signed []types.SignedCheckpoint
	err := k.signedCheckpoints.Walk(ctx, nil, func(_ string, checkpoint types.SignedCheckpoint) (bool, error) {
		signed = append(signed, checkpoint)
		return false, nil
	})

	return signed, err
}

// SignedByEthereumMajority reports whether the signers hold more than two thirds of the stake
// Ethereum will count for the next checkpoint: its ledger and, once it uses one, the Polygon
// stake list of the last checkpoint it accepted. Ethereum checks a checkpoint against that, not
// against Heimdall's voting power, so a checkpoint that falls short is not worth submitting.
func (k *Keeper) SignedByEthereumMajority(ctx context.Context, signatures types.CheckpointSignatures) (bool, error) {
	accepted, errAccepted := k.GetAcceptedStakeList(ctx)
	weights, errWeights := k.stakeKeeper.CheckpointWeights(ctx, accepted)
	if err := errors.Join(errAccepted, errWeights); err != nil {
		return false, err
	}

	signers := make(map[common.Address]struct{}, len(signatures.Signatures))
	for _, signature := range signatures.Signatures {
		signers[common.BytesToAddress(signature.ValidatorAddress)] = struct{}{}
	}

	total, signed := math.ZeroInt(), math.ZeroInt()
	for _, weight := range weights {
		total = total.Add(weight.Weight)
		if _, ok := signers[common.HexToAddress(weight.Signer)]; ok {
			signed = signed.Add(weight.Weight)
		}
	}

	return signed.MulRaw(3).GT(total.MulRaw(2)), nil
}

// recordSignedCheckpoint keeps a checkpoint signed since the native staking fork with what was
// signed, and makes effective what its Polygon stake list reflects. Every signed checkpoint is
// kept until Ethereum accepts one: a buffered checkpoint can expire and be replaced, and Ethereum
// can still accept the earlier one, so Heimdall must know the list of each.
func (k *Keeper) recordSignedCheckpoint(ctx sdk.Context, msg *types.MsgCheckpoint, checkpoint types.Checkpoint) error {
	// post-handlers apply the transaction voted on at the previous height
	txHeight := ctx.BlockHeight() - 1
	if !helper.IsNativeStaking(txHeight) {
		return nil
	}

	list, err := k.stakeKeeper.StakeListAt(ctx, uint64(txHeight-1))
	if err != nil {
		return err
	}
	signed := types.SignedCheckpoint{Checkpoint: checkpoint, SignData: signBytesWithList(msg, list), StakeList: list}

	return errors.Join(
		k.signedCheckpoints.Set(ctx, signedCheckpointKey(signed), signed),
		k.stakeKeeper.ApplySignedStakeList(ctx, list),
	)
}

// signedCheckpointKey identifies a signed checkpoint by the hash of what was signed.
func signedCheckpointKey(signed types.SignedCheckpoint) string {
	return common.Bytes2Hex(crypto.Keccak256(signed.SignData))
}

// acceptSignedCheckpoint replaces the buffered checkpoint with the signed checkpoint that an ack
// from Ethereum names, and records its Polygon stake list as the one Ethereum now holds. It does
// nothing when no checkpoint has been signed since the native staking fork. An ack for a
// checkpoint that is none of the signed ones fails: Heimdall would not know which list Ethereum
// weighs the next checkpoint with.
func (k *Keeper) acceptSignedCheckpoint(ctx context.Context, buffered *types.Checkpoint, msg *types.MsgCpAck) error {
	signed, err := k.GetSignedCheckpoints(ctx)
	if err != nil || len(signed) == 0 {
		return err
	}

	for _, candidate := range signed {
		checkpoint := candidate.Checkpoint
		if checkpoint.StartBlock != msg.StartBlock || checkpoint.EndBlock != msg.EndBlock || !bytes.Equal(checkpoint.RootHash, msg.RootHash) {
			continue
		}

		*buffered = checkpoint

		return errors.Join(
			k.stakeKeeper.AcceptStakeList(ctx, candidate.StakeList),
			k.acceptedStakeList.Set(ctx, candidate.StakeList),
			k.signedCheckpoints.Clear(ctx, nil),
		)
	}

	return errors.New("ack is for none of the signed checkpoints")
}
