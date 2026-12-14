package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"

	commonhex "github.com/0xPolygon/heimdall-v2/common/hex"
	"github.com/0xPolygon/heimdall-v2/helper"
	checkpointTypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	clerkTypes "github.com/0xPolygon/heimdall-v2/x/clerk/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
	topupTypes "github.com/0xPolygon/heimdall-v2/x/topup/types"
)

// sideTxWindow caps side-tx work, measured from ExtendVote entry. The precommit carries the
// milestone proposition, and it only counts if it reaches the next proposer before
// timeout_commit (500ms) runs out after the fast 2/3. Validators with a fast L1 finish their
// side txs in a few ms, so a validator still waiting on L1 at 800ms sends its whole vote
// (milestone included) too late. Side txs left out are voted by the others or retried later;
// a late milestone vote is not. var (not const) so tests can shorten it; tests that override
// it must not use t.Parallel().
var sideTxWindow = 250 * time.Millisecond

// sideTxMinSlice is the side-tx time kept after the milestone step when it produced no
// proposition (e.g. slow Bor used its whole share). The vote then has no milestone to lose, so
// side txs still get a short slice: up to voteWithSideTxsBudget when the step ended inside the
// window, or from its end when a slow Bor used the window. The full budget stays the outer limit.
var sideTxMinSlice = 100 * time.Millisecond

// voteWithSideTxsBudget is the end of side-tx work when the block has side txs and the milestone
// step ends inside the window: the side-tx window and the min slice stop by then. Only a slow
// milestone step (Bor past the window) makes the vote longer: with a proposition, only side txs
// whose results are already in memory are voted right after it; without one (nothing to lose),
// side txs get sideTxMinSlice after it, so the vote ends by about milestoneWithSideTxsBudget +
// sideTxMinSlice, still inside the outer budget. Without side txs the
// milestone keeps the full extendVoteBudget: it is then the only work, and if Bor is slow for
// most validators they vote late together and their votes still count, while a hard cap would
// drop the milestone everywhere.
var voteWithSideTxsBudget = 300 * time.Millisecond

// milestoneWithSideTxsBudget caps the milestone step when the block has side txs (mainnet:
// proposition generation is under 100ms in more than 99.999% of turns). It is the same half of
// the budget as before the side-tx window: cutting it shorter would drop a milestone that
// could still arrive in time. When the step runs past the side-tx window, only side txs whose
// receipts are already in memory are voted, so the vote leaves right after the milestone.
var milestoneWithSideTxsBudget = extendVoteBudget / 2

// sideTxAfterWindow is how long the side-tx loop may keep going after the window closes. Past
// the window every L1 or Bor call returns at once (its ctx has expired), so this time is only
// for txs whose receipts the store already holds: those are voted, the others stay unvoted.
var sideTxAfterWindow = 25 * time.Millisecond

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// requestReceipts starts background L1 receipt fetches for the side txs in txs without
// waiting; their side-tx work ends at deadline. It returns false when the caller has no
// background receipt store.
func (app *HeimdallApp) requestReceipts(hashes []common.Hash, deadline time.Time) bool {
	caller, ok := app.caller.(*helper.ContractCaller)
	if !ok {
		return false
	}
	return caller.RequestVoteReceipts(hashes, deadline)
}

// requestReceiptsForTx is the CheckTx hook: a side tx entering the mempool starts its L1
// receipt fetch, usually one or more blocks before this validator has to vote on it.
//
// Only a current validator prefetches (other nodes never vote), and a side msg is prefetched
// only when its signer is a current validator. Honest side msgs come from the validators' own
// bridges; without this, any funded account could make every validator fetch attacker-chosen
// hashes (fake or with huge receipts) from L1 before the tx is in a block, because msg handler
// checks do not run in CheckTx. Everything here is speculative: the vote lane is served first.
func (app *HeimdallApp) requestReceiptsForTx(ctx sdk.Context, tx sdk.Tx) {
	caller, ok := app.caller.(*helper.ContractCaller)
	if !ok {
		return
	}
	// The vote path reads the store only from Zurich on (side-tx window); before, prefetching
	// would only add L1 load.
	if !helper.IsZurichHardfork(ctx.BlockHeight() + 1) {
		return
	}
	if helper.GetConfig().DisableMempoolReceiptPrefetch {
		return
	}
	msgs := tx.GetMsgs()
	first := slices.IndexFunc(msgs, func(msg sdk.Msg) bool {
		_, ok := sideMsgSender(msg)
		return ok && app.sideTxCfg.GetSideHandler(msg) != nil
	})
	if first < 0 {
		return
	}
	// Keeper reads belong to the node and must not consume transaction gas.
	ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	self, err := helper.GetAddressString()
	if err != nil || !app.isCurrentValidator(ctx, self) {
		return
	}
	for _, msg := range msgs[first:] {
		sender, ok := sideMsgSender(msg)
		if !ok || app.sideTxCfg.GetSideHandler(msg) == nil {
			continue
		}
		if !app.isCurrentValidator(ctx, sender) {
			continue
		}
		app.prefetchForSideMsg(ctx, caller, msg, sender)
	}
}

// prefetchForSideMsg starts the external reads a validator's side msg will need in the vote: its
// L1 receipt (charged to the sender's own budget, so one validator key cannot use it all) and
// the contract or Bor reads the receipt store does not cover.
func (app *HeimdallApp) prefetchForSideMsg(ctx sdk.Context, caller *helper.ContractCaller, msg sdk.Msg, sender string) {
	if h, ok := extractTxHash(msg); ok {
		caller.RequestSpeculativeReceipts([]common.Hash{h}, sender)
	}
	switch m := msg.(type) {
	case *checkpointTypes.MsgCpAck:
		app.prefetchCheckpointAck(ctx, caller, m)
	case *checkpointTypes.MsgCheckpoint:
		app.prefetchCheckpoint(ctx, caller, m)
	case *stakeTypes.MsgValidatorJoin:
		app.prefetchValidatorJoin(ctx, caller, m)
	}
}

// prefetchCheckpoint starts the Bor reads that validate a new checkpoint (blocks exist, root
// hash). Only the checkpoint the side handler can accept is read: from the current proposer,
// starting right after the last checkpoint. Bor root hashes are expensive, so no other range.
func (app *HeimdallApp) prefetchCheckpoint(ctx sdk.Context, caller *helper.ContractCaller, cp *checkpointTypes.MsgCheckpoint) {
	if cp.StartBlock >= cp.EndBlock {
		return
	}
	expectedStart := uint64(0)
	if last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx); err == nil {
		expectedStart = last.EndBlock + 1
	} else if !errors.Is(err, checkpointTypes.ErrNoCheckpointFound) {
		return
	}
	if cp.StartBlock != expectedStart {
		return
	}
	valSet, err := app.StakeKeeper.GetValidatorSet(ctx)
	if err != nil || valSet.Proposer == nil || commonhex.FormatAddress(valSet.Proposer.Signer) != commonhex.FormatAddress(cp.Proposer) {
		return
	}
	params, err := app.CheckpointKeeper.GetParams(ctx)
	if err != nil || cp.EndBlock-cp.StartBlock+1 > params.MaxCheckpointLength {
		return
	}
	chainParams, err := app.ChainManagerKeeper.GetParams(ctx)
	if err != nil {
		return
	}
	if !caller.AllowMempoolRead(cp.Proposer) {
		return
	}
	caller.PrefetchCheckpointRoot(cp.StartBlock, cp.EndBlock, params.MaxCheckpointLength, chainParams.BorChainTxConfirmations)
}

// prefetchValidatorJoin starts the stake manager read that checks a joining validator is staked
// on L1.
func (app *HeimdallApp) prefetchValidatorJoin(ctx sdk.Context, caller *helper.ContractCaller, join *stakeTypes.MsgValidatorJoin) {
	chainParams, err := app.ChainManagerKeeper.GetParams(ctx)
	if err != nil {
		return
	}
	inst, err := caller.GetStakeManagerInstance(chainParams.ChainParams.StakingManagerAddress)
	if err != nil {
		return
	}
	if !caller.AllowMempoolRead(join.From) {
		return
	}
	caller.PrefetchValidatorInfo(join.ValId, inst)
}

// prefetchCheckpointAck starts the root chain read that validates a checkpoint ACK, so the vote
// finds it ready instead of starting it inside its short window. Only the ACK number the side
// handler can accept (last checkpoint + 1) is read: one validator key cannot start reads for
// arbitrary numbers.
func (app *HeimdallApp) prefetchCheckpointAck(ctx sdk.Context, caller *helper.ContractCaller, ack *checkpointTypes.MsgCpAck) {
	expected := uint64(1)
	if last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx); err == nil {
		expected = last.Id + 1
	} else if !errors.Is(err, checkpointTypes.ErrNoCheckpointFound) {
		return
	}
	if ack.Number != expected || !caller.AllowMempoolRead(ack.From) {
		return
	}
	app.prefetchAckHeader(ctx, caller, expected)
}

func (app *HeimdallApp) pruneVoteReadRetries(ctx sdk.Context, caller *helper.ContractCaller) {
	caller.PruneVoteReadRetries(func(id uint64) bool {
		exists, err := app.StakeKeeper.DoesValIdExist(ctx, id)
		return err == nil && exists
	}, func(start uint64) bool {
		last, err := app.CheckpointKeeper.GetLastCheckpoint(ctx)
		return err == nil && last.EndBlock >= start
	})
}

// The bridge can rebroadcast minutes later. Intervening votes refresh the buffered
// checkpoint's header until the ACK is applied or the buffer is replaced.
func (app *HeimdallApp) refreshPendingAck(ctx sdk.Context, caller *helper.ContractCaller) {
	pending, err := app.CheckpointKeeper.GetCheckpointFromBuffer(ctx)
	if err == nil && pending.Id != 0 {
		app.prefetchAckHeader(ctx, caller, pending.Id)
	}
}

func (app *HeimdallApp) prefetchAckHeader(ctx sdk.Context, caller *helper.ContractCaller, number uint64) {
	chainParams, err := app.ChainManagerKeeper.GetParams(ctx)
	if err != nil {
		return
	}
	params, err := app.CheckpointKeeper.GetParams(ctx)
	if err != nil {
		return
	}
	inst, err := caller.GetRootChainInstance(chainParams.ChainParams.RootChainAddress)
	if err != nil {
		return
	}
	caller.PrefetchHeaderInfo(number, inst, params.ChildChainBlockInterval)
}

// sideMsgSender returns the signer of a side msg that carries an L1 tx hash (or, for a
// checkpoint ACK, needs a root chain read): the field bound to
// the tx signature (cosmos.msg.v1.signer), so it cannot be set to someone else's address.
func sideMsgSender(msg sdk.Msg) (string, bool) {
	switch m := msg.(type) {
	case *clerkTypes.MsgEventRecord:
		return m.From, true
	case *checkpointTypes.MsgCpAck:
		return m.From, true
	case *checkpointTypes.MsgCheckpoint:
		return m.Proposer, true
	case *topupTypes.MsgTopupTx:
		return m.Proposer, true
	case *stakeTypes.MsgValidatorJoin:
		return m.From, true
	case *stakeTypes.MsgStakeUpdate:
		return m.From, true
	case *stakeTypes.MsgSignerUpdate:
		return m.From, true
	case *stakeTypes.MsgValidatorExit:
		return m.From, true
	default:
		return "", false
	}
}

// isCurrentValidator reports whether address is in the current validator set, without logging
// on misses (it runs in CheckTx for every side tx).
func (app *HeimdallApp) isCurrentValidator(ctx sdk.Context, address string) bool {
	ackCount, err := app.CheckpointKeeper.GetAckCount(ctx)
	if err != nil {
		return false
	}
	validator, err := app.StakeKeeper.GetValidatorInfo(ctx, address)
	if err != nil {
		return false
	}
	return validator.IsCurrentValidator(ackCount)
}

// prepareSideTxWork returns the ctx side handlers run with, the end of side-tx work and the
// ctx's cancel func, and starts the receipt prefetch. Under the budget, handlers get a ctx with
// that deadline: a slow L1 call returns at the window end instead of holding the vote.
func (app *HeimdallApp) prepareSideTxWork(ctx sdk.Context, inputs *voteReceiptInputs, budgetActive, hasMilestone bool, startTime, deadline time.Time, logger log.Logger) (sdk.Context, time.Time, context.CancelFunc) {
	if !budgetActive {
		app.prefetchReceipts(ctx, inputs.collect(app, time.Time{}), logger)
		return ctx, deadline, func() {}
	}
	sideTxDeadline := sideTxDeadlineFor(startTime, deadline, time.Now(), hasMilestone)
	sCtx, sCancel := context.WithDeadline(ctx.Context(), sideTxDeadline)
	// Receipt lookups under this ctx use the background store's vote lane.
	sideCtx := ctx.WithContext(helper.WithVoteReceipts(sCtx))

	// Every hash stored or queued on the vote lane (many already fetched from CheckTx): the
	// handlers read from the store, nothing here waits on a batch call. If the store refused
	// any hash, a bounded batch prefetch covers the block: it takes at most half of the window
	// time left, so side handlers always keep the other half (a fast L1 answers the batch in a
	// few ms; a slow one must not eat the whole window).
	hashes := inputs.collect(app, sideTxDeadline)
	if !app.requestReceipts(hashes, sideTxDeadline) {
		if prefetchEnd := minTime(startTime.Add(prefetchReceiptsTimeout), time.Now().Add(time.Until(sideTxDeadline)/2)); time.Now().Before(prefetchEnd) {
			pCtx, pCancel := context.WithDeadline(ctx.Context(), prefetchEnd)
			app.prefetchReceipts(ctx.WithContext(pCtx), hashes, logger)
			pCancel()
		}
	}
	return sideCtx, sideTxDeadline, sCancel
}

// sideTxDeadlineFor returns when side-tx work ends for a vote that started at startTime, with
// outer deadline, once the milestone step ended at now:
//   - normally the side-tx window end;
//   - with no milestone (nothing to lose), at least a short slice: up to voteWithSideTxsBudget
//     when the step ended inside the window, or from now when a slow Bor used the window;
//   - when a slow milestone step ended after the window, now: the grace after it still votes
//     side txs whose receipts are already in memory.
func sideTxDeadlineFor(startTime, deadline, now time.Time, hasMilestone bool) time.Time {
	end := minTime(startTime.Add(sideTxWindow), deadline)
	if hasMilestone {
		if now.After(end) {
			return now
		}
		return end
	}
	hardEnd := minTime(startTime.Add(voteWithSideTxsBudget), deadline)
	if !now.Before(startTime.Add(sideTxWindow)) {
		hardEnd = deadline
	}
	if sliceEnd := minTime(now.Add(sideTxMinSlice), hardEnd); sliceEnd.After(end) {
		end = sliceEnd
	}
	return end
}
