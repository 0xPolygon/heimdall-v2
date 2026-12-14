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
	"github.com/0xPolygon/heimdall-v2/metrics"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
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
	sortSignedCheckpoints(signed)

	return signed, err
}

// SignedByEthereumMajority reports whether the signers hold more than two thirds of the stake
// Ethereum will count for the next checkpoint: its ledger and, once it uses one, the Polygon
// stake list of the checkpoint before, which it will have accepted by then. Ethereum checks a
// checkpoint against that, not against Heimdall's voting power, so a checkpoint that falls short
// is not worth submitting.
func (k *Keeper) SignedByEthereumMajority(ctx context.Context, signatures types.CheckpointSignatures) (bool, error) {
	previous, err := k.previousStakeList(ctx)
	if err != nil {
		return false, err
	}

	return k.heldByEthereumMajority(ctx, previous, signatures.Signatures)
}

// heldByEthereumMajority reports whether the signers hold more than two thirds of the stake
// Ethereum counts for a checkpoint that follows one with the given list.
func (k *Keeper) heldByEthereumMajority(ctx context.Context, previous *stakeTypes.StakeList, signatures []types.CheckpointSignature) (bool, error) {
	weights, err := k.stakeKeeper.CheckpointWeights(ctx, previous)
	if err != nil {
		return false, err
	}

	signers := make(map[common.Address]struct{}, len(signatures))
	for _, signature := range signatures {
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

// fallsShort reports whether the signers of a checkpoint that follows one with the given list
// hold too little of what Ethereum counts for it to accept the checkpoint. A count that fails
// says so too: the checkpoint is kept either way, because Ethereum can accept whatever validators
// have signed.
func (k *Keeper) fallsShort(ctx context.Context, previous *stakeTypes.StakeList, signatures []types.CheckpointSignature) bool {
	enough, err := k.heldByEthereumMajority(ctx, previous, signatures)
	if err != nil {
		k.Logger(ctx).Error("Cannot count a signed checkpoint as Ethereum will, it is short until it can be", hmTypes.LogKeyError, err)
		return true
	}
	if !enough {
		metrics.RecordCheckpointSignerShortfall()
	}

	return !enough
}

// applySignedListIf makes effective what a signed checkpoint's Polygon stake list reflects, if
// apply is set. For a short checkpoint that waits until its signers hold enough, or Ethereum
// accepts it anyway: Ethereum still counts the leaving validators and the old keys for it, so
// they stay in the set to sign it again.
func (k *Keeper) applySignedListIf(ctx context.Context, apply bool, list stakeTypes.StakeList) error {
	if !apply {
		return nil
	}

	return k.stakeKeeper.ApplySignedStakeList(ctx, list)
}

// recordSignedCheckpoint keeps a checkpoint signed since the native staking fork with what was
// signed, and makes effective what its Polygon stake list reflects unless it is short. Whatever
// most of the voting power signs is kept, short of Ethereum's count or not: the signatures are
// public, and Ethereum can accept the checkpoint from anyone who sends them.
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
	// the app stored the signatures of the transaction before running its post-handler
	signatures, errSignatures := k.GetCheckpointSignatures(ctx)
	ahead, errAhead := k.isSignedAhead(ctx)
	// read before the checkpoint is stored: Ethereum weighs it with the list of the one before it
	previous, errPrevious := k.previousStakeList(ctx)
	if err := errors.Join(errSignatures, errAhead, errPrevious); err != nil {
		return err
	}
	signed := types.SignedCheckpoint{Checkpoint: checkpoint, SignData: signBytesWithList(msg, list), StakeList: list, Signatures: signatures.Signatures}
	signed.Short = k.fallsShort(ctx, previous, signed.Signatures)

	return errors.Join(
		k.signedCheckpoints.Set(ctx, signedCheckpointKey(signed), signed),
		k.applySignedListIf(ctx, !signed.Short, list),
		k.rotateProposerIf(ctx, ahead),
	)
}

// signedCheckpointKey identifies a signed checkpoint by the hash of what was signed.
func signedCheckpointKey(signed types.SignedCheckpoint) string {
	return common.Bytes2Hex(crypto.Keccak256(signed.SignData))
}

// acceptSignedCheckpoint replaces the buffered checkpoint with the signed checkpoint that an ack
// from Ethereum names, and records its Polygon stake list as the one Ethereum now holds. It
// reports whether checkpoints were signed ahead of Ethereum before the ack. Then only the oldest
// can have been accepted and the others keep waiting; otherwise the others replaced each other
// and go. An ack for a signed checkpoint it cannot be for fails: Heimdall would not know which
// list Ethereum weighs the next checkpoint with.
func (k *Keeper) acceptSignedCheckpoint(ctx context.Context, buffered *types.Checkpoint, msg *types.MsgCpAck) (bool, error) {
	signed, errSigned := k.GetSignedCheckpoints(ctx)
	ahead, errAhead := k.isSignedAhead(ctx)
	if err := errors.Join(errSigned, errAhead); err != nil || len(signed) == 0 {
		return ahead, err
	}
	if ahead {
		signed = signed[:1]
	}

	for _, candidate := range signed {
		checkpoint := candidate.Checkpoint
		if checkpoint.StartBlock != msg.StartBlock || checkpoint.EndBlock != msg.EndBlock || !bytes.Equal(checkpoint.RootHash, msg.RootHash) {
			continue
		}

		*buffered = checkpoint

		return ahead, errors.Join(
			// Ethereum accepted it short by Heimdall's count: what its list reflects was not applied yet
			k.applySignedListIf(ctx, candidate.Short, candidate.StakeList),
			k.stakeKeeper.AcceptStakeList(ctx, candidate.StakeList),
			k.acceptedStakeList.Set(ctx, candidate.StakeList),
			k.removeAccepted(ctx, candidate, ahead),
		)
	}

	return ahead, errors.New("ack is for none of the signed checkpoints it can be for")
}

// removeAccepted drops the accepted checkpoint from the signed ones, and with it the ones that
// replaced each other when checkpoints were not signed ahead.
func (k *Keeper) removeAccepted(ctx context.Context, accepted types.SignedCheckpoint, ahead bool) error {
	if ahead {
		return k.signedCheckpoints.Remove(ctx, signedCheckpointKey(accepted))
	}

	return k.signedCheckpoints.Clear(ctx, nil)
}
