package keeper

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// isSignedAhead reports whether checkpoints are signed ahead of Ethereum.
//
// Until Ethereum has accepted a checkpoint signed since the native staking fork, Heimdall signs
// one checkpoint and waits for its ack. From then on a checkpoint is signed as soon as the one
// before it is signed: each carries the Polygon stake list that Ethereum weighs the next one's
// signatures with, so the checkpoints that wait form a chain, and Ethereum accepts them in that
// order. Either way a signed checkpoint is never replaced: Ethereum can accept it from anyone
// who has the signatures, so Heimdall signs it again until Ethereum does.
//
// Before the fork nothing is read: the message handler's reads are metered, and its gas must not
// differ from a binary without this code.
func (k *Keeper) isSignedAhead(ctx context.Context) (bool, error) {
	if !helper.IsNativeStaking(sdk.UnwrapSDKContext(ctx).BlockHeight()) {
		return false, nil
	}

	return k.acceptedStakeList.Has(ctx)
}

// unaccepted returns the checkpoints signed since the native staking fork that Ethereum has not
// accepted, oldest first: at most one until checkpoints are signed ahead. Before the fork nothing
// is read.
func (k *Keeper) unaccepted(ctx context.Context) ([]types.SignedCheckpoint, error) {
	if !helper.IsNativeStaking(sdk.UnwrapSDKContext(ctx).BlockHeight()) {
		return nil, nil
	}

	return k.GetSignedCheckpoints(ctx)
}

// waiting returns the signed checkpoints that wait for Ethereum, oldest first, once checkpoints
// are signed ahead. Until then it returns none: the next checkpoint continues the last one
// Ethereum accepted.
func (k *Keeper) waiting(ctx context.Context) ([]types.SignedCheckpoint, error) {
	ahead, err := k.isSignedAhead(ctx)
	if err != nil || !ahead {
		return nil, err
	}

	return k.unaccepted(ctx)
}

// roomAhead reports whether checkpoints are signed ahead of Ethereum, and fails when another
// checkpoint cannot be signed now. Before they are signed ahead that is while a signed one waits
// for Ethereum. After, it is when as many wait as may, the last one signed is short of
// Ethereum's count, or Ethereum's time to accept the oldest has passed. A checkpoint in the way
// is signed again, not replaced, and a block never asks validators to sign both a new checkpoint
// and an old one.
func (k *Keeper) roomAhead(ctx context.Context) (bool, error) {
	ahead, errAhead := k.isSignedAhead(ctx)
	queue, errQueue := k.unaccepted(ctx)
	if err := errors.Join(errAhead, errQueue); err != nil || len(queue) == 0 {
		return ahead, err
	}

	oldest, newest := queue[0], queue[len(queue)-1]
	if !ahead {
		return ahead, fmt.Errorf("checkpoint %d is signed and waits for Ethereum, it is signed again and not replaced", oldest.Checkpoint.Id)
	}
	if len(queue) >= types.MaxSignedCheckpoints {
		return ahead, fmt.Errorf("%d signed checkpoints wait for Ethereum, no more are signed until it accepts one", len(queue))
	}
	if newest.Short {
		return ahead, fmt.Errorf("checkpoint %d is short of what Ethereum counts, no more are signed until it is signed again", newest.Checkpoint.Id)
	}

	params, err := k.GetParams(ctx)
	if err != nil {
		return ahead, err
	}
	if k.isOverdue(ctx, oldest, params) {
		return ahead, fmt.Errorf("checkpoint %d waits for Ethereum past its time, no more are signed until it is signed again", oldest.Checkpoint.Id)
	}

	return ahead, nil
}

// isOverdue reports whether Ethereum's time to accept the checkpoint has passed at the block's time.
func (k *Keeper) isOverdue(ctx context.Context, signed types.SignedCheckpoint, params types.Params) bool {
	now := uint64(sdk.UnwrapSDKContext(ctx).BlockTime().Unix())

	return isCheckpointBufferExpired(signed.Checkpoint, now, uint64(params.CheckpointBufferTime.Seconds()))
}

// newestWaiting returns the last checkpoint signed of the ones that wait for Ethereum, or nil
// when none waits.
func (k *Keeper) newestWaiting(ctx context.Context) (*types.SignedCheckpoint, error) {
	queue, err := k.waiting(ctx)
	if err != nil || len(queue) == 0 {
		return nil, err
	}

	return &queue[len(queue)-1], nil
}

// checkpointTip returns the checkpoint that the next one continues: the last one signed when
// checkpoints wait for Ethereum, and otherwise the last one it accepted.
func (k *Keeper) checkpointTip(ctx context.Context) (types.Checkpoint, error) {
	newest, err := k.newestWaiting(ctx)
	if err != nil {
		return types.Checkpoint{}, err
	}
	if newest == nil {
		return k.GetLastCheckpoint(ctx)
	}

	return newest.Checkpoint, nil
}

// previousStakeList returns the Polygon stake list that Ethereum will weigh the next signed
// checkpoint with: the list of the checkpoint before it, signed or accepted. It is nil while
// Ethereum counts its ledger alone.
func (k *Keeper) previousStakeList(ctx context.Context) (*stakeTypes.StakeList, error) {
	newest, err := k.newestWaiting(ctx)
	if err != nil {
		return nil, err
	}
	if newest == nil {
		return k.GetAcceptedStakeList(ctx)
	}

	return &newest.StakeList, nil
}

// bufferSigned puts a newly signed checkpoint in the buffer, unless it waits behind others: the
// buffer holds the checkpoint Ethereum is to accept next.
func (k *Keeper) bufferSigned(ctx context.Context, checkpoint types.Checkpoint) error {
	queue, err := k.waiting(ctx)
	if err != nil || len(queue) > 0 {
		return err
	}

	return k.SetCheckpointBuffer(ctx, checkpoint)
}

// flushAcked empties the buffer after an ack, and moves in the oldest checkpoint that waits for
// Ethereum, if any. Ethereum's time to accept it starts now.
func (k *Keeper) flushAcked(ctx sdk.Context) error {
	if err := k.FlushCheckpointBuffer(ctx); err != nil {
		return err
	}

	queue, err := k.waiting(ctx)
	if err != nil || len(queue) == 0 {
		return err
	}

	return k.restartHead(ctx, queue[0])
}

// restartHead stores the oldest waiting checkpoint and buffers it, with the block's time as the
// start of Ethereum's time to accept it.
func (k *Keeper) restartHead(ctx sdk.Context, head types.SignedCheckpoint) error {
	head.Checkpoint.Timestamp = uint64(ctx.BlockTime().Unix())

	return errors.Join(
		k.signedCheckpoints.Set(ctx, signedCheckpointKey(head), head),
		k.SetCheckpointBuffer(ctx, head.Checkpoint),
	)
}

// signAgain adds signatures to a checkpoint that waits for Ethereum. A short one is counted
// again as Ethereum will: once its signers hold enough it is short no more, and what its stake
// list reflects takes effect. A count that fails leaves it short. Ethereum's time to accept the
// oldest starts again.
func (k *Keeper) signAgain(ctx sdk.Context, candidate resignCandidate, added []types.CheckpointSignature) error {
	signed := candidate.SignedCheckpoint
	signed.Signatures = mergeSignatures(signed.Signatures, added)
	signed.Short = signed.Short && k.fallsShort(ctx, candidate.previous, signed.Signatures)

	var errStore error
	if candidate.oldest {
		errStore = k.restartHead(ctx, signed)
	} else {
		errStore = k.signedCheckpoints.Set(ctx, signedCheckpointKey(signed), signed)
	}

	return errors.Join(errStore, k.applySignedListIf(ctx, candidate.Short && !signed.Short, signed.StakeList))
}

// rotateProposerIf selects the next checkpoint proposer if rotate is set. Signed ahead of
// Ethereum, the proposer changes when a checkpoint is signed, since the next one does not wait
// for its ack. Otherwise it changes at the ack.
func (k *Keeper) rotateProposerIf(ctx context.Context, rotate bool) error {
	if !rotate {
		return nil
	}

	return k.stakeKeeper.IncrementAccum(ctx, 1)
}

// sortSignedCheckpoints orders signed checkpoints by number, and same-numbered ones, which
// replaced each other before checkpoints were signed ahead, by what was signed.
func sortSignedCheckpoints(signed []types.SignedCheckpoint) {
	slices.SortFunc(signed, func(a, b types.SignedCheckpoint) int {
		return cmp.Or(cmp.Compare(a.Checkpoint.Id, b.Checkpoint.Id), bytes.Compare(a.SignData, b.SignData))
	})
}

// mergeSignatures adds the new signatures to the old ones, one per validator, in address order. A
// validator's new signature replaces its old one.
func mergeSignatures(old, added []types.CheckpointSignature) []types.CheckpointSignature {
	merged := slices.Clone(added)
	for _, signature := range old {
		if !slices.ContainsFunc(added, func(s types.CheckpointSignature) bool {
			return bytes.Equal(s.ValidatorAddress, signature.ValidatorAddress)
		}) {
			merged = append(merged, signature)
		}
	}
	slices.SortFunc(merged, func(a, b types.CheckpointSignature) int {
		return bytes.Compare(a.ValidatorAddress, b.ValidatorAddress)
	})

	return merged
}
