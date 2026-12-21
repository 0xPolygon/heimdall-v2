package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"cosmossdk.io/log"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtTypes "github.com/cometbft/cometbft/types"
	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/codec/unknownproto"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/jsonpb"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/common"

	commonhex "github.com/0xPolygon/heimdall-v2/common/hex"
	"github.com/0xPolygon/heimdall-v2/common/strutil"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	heimdallTypes "github.com/0xPolygon/heimdall-v2/types"
	borTypes "github.com/0xPolygon/heimdall-v2/x/bor/types"
	checkpointTypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	clerkTypes "github.com/0xPolygon/heimdall-v2/x/clerk/types"
	milestoneAbci "github.com/0xPolygon/heimdall-v2/x/milestone/abci"
	milestoneTypes "github.com/0xPolygon/heimdall-v2/x/milestone/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
	topupTypes "github.com/0xPolygon/heimdall-v2/x/topup/types"
)

// prepareProposalBudget caps total handler wall-clock measured from handler
// entry so PrepareProposal returns inside the 1s timeout_propose. The 500ms
// ceiling leaves slack for network latency before the round closes.
// var (not const) so tests can shorten it; tests that override it must not
// use t.Parallel().
var prepareProposalBudget = 500 * time.Millisecond

// extendVoteBudget caps total handler wall-clock so ExtendVote returns inside
// the 1s timeout_precommit. var (not const) so tests can shorten it; tests
// that override it must not use t.Parallel().
var extendVoteBudget = 800 * time.Millisecond

// NewPrepareProposalHandler prepares the proposal after validating the vote extensions
func (app *HeimdallApp) NewPrepareProposalHandler() sdk.PrepareProposalHandler {
	return func(ctx sdk.Context, req *abci.RequestPrepareProposal) (*abci.ResponsePrepareProposal, error) {
		startTime := time.Now()
		defer metrics.RecordABCIHandlerDuration(metrics.PrepareProposalDuration, startTime)

		logger := app.Logger()

		validatorSet, err := app.getValidatorSetForHeight(ctx, req.Height)
		if err != nil {
			logger.Error("Error occurred while getting validator set for height in PrepareProposal", "error", err, "height", req.Height)
			return nil, err
		}

		if err := app.prepareCommit(ctx, req, validatorSet); err != nil {
			return nil, err
		}

		// prepare the proposal with the vote extensions and the validators set's votes
		var txs [][]byte
		bz, err := req.LocalLastCommit.Marshal()
		if err != nil {
			logger.Error("Error occurred while marshaling the LocalLastCommit in prepare proposal", "error", err)
			return nil, err
		}
		txs = append(txs, bz)

		// Size the proposal as CometBFT validates it (types.Txs.Validate ->
		// ComputeProtoSizeForTxs): the proto-encoded size of Data.Txs, not raw len.
		totalTxBytes := cmtTypes.ComputeProtoSizeForTxs([]cmtTypes.Tx{bz})
		sideTxsCount := 0

		deadline := startTime.Add(prepareProposalBudget)
		for i, proposedTx := range req.Txs {
			if !time.Now().Before(deadline) {
				logger.Warn("prepare proposal budget exhausted, returning early",
					"remaining_txs", len(req.Txs)-i,
					"elapsed", time.Since(startTime))
				break
			}

			proposedTxBytes := cmtTypes.ComputeProtoSizeForTxs([]cmtTypes.Tx{proposedTx})

			// check if the total tx bytes exceed the max tx bytes of the request
			if totalTxBytes+proposedTxBytes > req.MaxTxBytes {
				continue
			}

			tx, err := app.TxDecode(proposedTx)
			if err != nil {
				return nil, fmt.Errorf("error occurred while decoding tx bytes in PrepareProposalHandler. Error: %w", err)
			}

			// ensure we allow transactions with only one side msg inside
			sideHandlersCount := sidetxs.CountSideHandlers(app.sideTxCfg, tx)
			if sideHandlersCount > 1 {
				continue
			}
			if helper.IsZurichHardfork(req.Height) && sideHandlersCount == 1 && sideTxsCount >= maxSideTxResponsesCount {
				logger.Debug("Skipping side tx because max side tx responses count reached",
					"maxSideTxResponsesCount", maxSideTxResponsesCount)
				continue
			}

			// Check for MsgVoteProducers and apply VEBLOP validation during PrepareProposal
			shouldSkip := false
			msgs := tx.GetMsgs()
			for _, msg := range msgs {
				if _, ok := msg.(*borTypes.MsgVoteProducers); ok {
					if err := app.BorKeeper.CanVoteProducers(ctx); err != nil {
						logger.Info("Skipping MsgVoteProducers in PrepareProposal", "error", err)
						shouldSkip = true
						break
					}
				}
				if downtimeMsg, ok := msg.(*borTypes.MsgSetProducerDowntime); ok {
					if err := app.BorKeeper.CanSetProducerDowntime(sdk.UnwrapSDKContext(ctx)); err != nil {
						logger.Info("Skipping MsgSetProducerDowntime in PrepareProposal", "error", err)
						shouldSkip = true
						break
					}
					if downtimeMsg.TargetProducerId != borTypes.RoundRobinDefault {
						if err := app.BorKeeper.CanUseTargetProducer(sdk.UnwrapSDKContext(ctx)); err != nil {
							logger.Info("Skipping MsgSetProducerDowntime with TargetProducerId in PrepareProposal", "error", err)
							shouldSkip = true
							break
						}
					}
				}
			}

			if shouldSkip {
				continue
			}

			_, err = app.PrepareProposalVerifyTx(tx)
			if err != nil {
				logger.Warn("RunTx returned an error in PrepareProposal", "error", err)
				continue
			}

			if sideHandlersCount == 1 {
				sideTxsCount++
			}
			totalTxBytes += proposedTxBytes
			txs = append(txs, proposedTx)
		}

		// check if there are less than 1 txs in the request
		if len(txs) < 1 {
			logger.Error(fmt.Sprintf("unexpected behaviour, less than 1 txs proposed by %s", req.ProposerAddress))
			return nil, fmt.Errorf("unexpected behaviour, less than 1 txs proposed by %s", req.ProposerAddress)
		}

		return &abci.ResponsePrepareProposal{Txs: txs}, nil
	}
}

// NewProcessProposalHandler processes the proposal, validates the vote extensions, and reject the proposal in case
// there's no majority. It is implemented by all the validators.
func (app *HeimdallApp) NewProcessProposalHandler() sdk.ProcessProposalHandler {
	return func(ctx sdk.Context, req *abci.RequestProcessProposal) (*abci.ResponseProcessProposal, error) {
		startTime := time.Now()
		defer metrics.RecordABCIHandlerDuration(metrics.ProcessProposalDuration, startTime)

		logger := app.Logger()

		validatorSet, err := app.getValidatorSetForHeight(ctx, req.Height)
		if err != nil {
			logger.Error("Error occurred while getting validator set for height in ProcessProposal", "error", err, "height", req.Height)
			return nil, err
		}

		// check if there are any txs in the request
		if len(req.Txs) < 1 {
			logger.Error("Unexpected behaviour, no txs found in the proposal")
			return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
		}

		if hasOverNestedTx(app.InterfaceRegistry(), req.Height, req.Txs[1:]) {
			logger.Error("Rejecting proposal: a transaction exceeds the message nesting bound")
			return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
		}

		// extract the ExtendedCommitInfo from the txs (it is encoded at the beginning, index 0)
		extCommitInfo := new(abci.ExtendedCommitInfo)
		extendedCommitTx := req.Txs[0]
		// The decoder allocates per record even for ones every later check skips, so bound the
		// count on the wire before Unmarshal.
		if helper.IsKarwar(req.Height) {
			records, err := extendedCommitVoteCount(extendedCommitTx)
			if err != nil || records > len(req.ProposedLastCommit.Votes) {
				logger.Error("Rejecting proposal: extended commit record count exceeds the last commit",
					"records", records, "expected", len(req.ProposedLastCommit.Votes), "error", err)
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}
		}
		if err := extCommitInfo.Unmarshal(extendedCommitTx); err != nil {
			logger.Error("Error occurred while decoding ExtendedCommitInfo", "height", req.Height, "error", err)
			return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
		}

		if extCommitInfo.Round != req.ProposedLastCommit.Round {
			logger.Error("Received commit round does not match expected round", "expected", req.ProposedLastCommit.Round, "got", extCommitInfo.Round)
			return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
		}

		// Verify the proposer hasn't omitted any committing validators' vote extensions
		if helper.IsPhuketHardfork(req.Height) {
			if err := ValidateVoteExtensionsCompleteness(req.ProposedLastCommit.Votes, extCommitInfo.Votes); err != nil {
				logger.Error("Vote extensions completeness check failed, rejecting proposal", "error", err)
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}
		}

		if err := app.validateProposalCommit(ctx, req, extCommitInfo, validatorSet); err != nil {
			logger.Error("Invalid proposal commit", "error", err)
			return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
		}

		sideTxsCount := 0
		for _, tx := range req.Txs[1:] {
			txn, err := app.TxDecode(tx)
			if err != nil {
				logger.Error("Error occurred while decoding tx bytes in ProcessProposalHandler", "error", err)
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}

			// ensure we allow transactions with only one side msg inside
			sideHandlersCount := sidetxs.CountSideHandlers(app.sideTxCfg, txn)
			if sideHandlersCount > 1 {
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}
			if sideHandlersCount == 1 {
				sideTxsCount++
			}
			if helper.IsZurichHardfork(req.Height) && sideTxsCount > maxSideTxResponsesCount {
				logger.Error("Rejecting proposal because side tx count exceeds max side tx responses count",
					"sideTxsCount", sideTxsCount, "maxSideTxResponsesCount", maxSideTxResponsesCount)
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}

			// Check for MsgVoteProducers and apply VEBLOP validation to reject malicious proposals
			msgs := txn.GetMsgs()
			for _, msg := range msgs {
				if _, ok := msg.(*borTypes.MsgVoteProducers); ok {
					if err := app.BorKeeper.CanVoteProducers(ctx); err != nil {
						logger.Error("Rejecting proposal with invalid MsgVoteProducers", "error", err)
						return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
					}
				}
				if downtimeMsg, ok := msg.(*borTypes.MsgSetProducerDowntime); ok {
					if err := app.BorKeeper.CanSetProducerDowntime(sdk.UnwrapSDKContext(ctx)); err != nil {
						logger.Error("Rejecting proposal with invalid MsgSetProducerDowntime", "error", err)
						return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
					}
					if downtimeMsg.TargetProducerId != borTypes.RoundRobinDefault {
						if err := app.BorKeeper.CanUseTargetProducer(sdk.UnwrapSDKContext(ctx)); err != nil {
							logger.Error("Rejecting proposal with MsgSetProducerDowntime containing TargetProducerId before fork height", "error", err)
							return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
						}
					}
				}
			}

			if _, err := app.ProcessProposalVerifyTx(tx); err != nil {
				// this should never happen, as the txs have already been checked in PrepareProposal
				logger.Error("RunTx returned an error in ProcessProposal", "error", err)
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}
		}

		// if all validations passed
		return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_ACCEPT}, nil
	}
}

// ExtendVoteHandler extends pre-commit vote
func (app *HeimdallApp) ExtendVoteHandler() sdk.ExtendVoteHandler {
	return func(ctx sdk.Context, req *abci.RequestExtendVote) (*abci.ResponseExtendVote, error) {
		startTime := time.Now()

		logger := app.Logger()
		logger.Debug("Extending Vote", "height", ctx.BlockHeight())

		// BaseApp leaves the time unset; side handlers judge expiry by the voted block's time.
		ctx = ctx.WithBlockTime(req.Time)

		budgetActive := helper.IsZurichHardfork(req.Height)
		deadline := startTime.Add(extendVoteBudget)

		// Clamp ctx so every RPC reachable from this handler returns inside timeout_precommit.
		if budgetActive {
			dCtx, dCancel := context.WithDeadline(ctx.Context(), deadline)
			defer dCancel()
			ctx = ctx.WithContext(dCtx)
		}

		var extendVoteCaller *helper.ContractCaller
		if caller, ok := app.caller.(*helper.ContractCaller); ok {
			extendVoteCaller = caller
			extendVoteCaller.BeginPrefetchRound()
		}

		defer func() {
			if r := recover(); r != nil {
				buf := make([]byte, 1<<16)
				n := runtime.Stack(buf, false)
				logger.Error(
					"panic in ExtendVoteHandler",
					"panic", r,
					"stack", string(buf[:n]),
				)
				panic(r)
			}
		}()

		defer func() {
			if extendVoteCaller != nil {
				extendVoteCaller.EndPrefetchRound()
			}
			metrics.RecordABCIHandlerDuration(metrics.ExtendVoteDuration, startTime)
		}()

		// check if VEs are enabled
		if err := checkIfVoteExtensionsDisabled(ctx, req.Height); err != nil {
			return nil, err
		}

		// prepare the side tx responses
		sideTxRes := make([]sidetxs.SideTxResponse, 0)

		// extract the ExtendedVoteInfo from the txs (it is encoded at the beginning, index 0)
		extCommitInfo := new(abci.ExtendedCommitInfo)

		// check whether ExtendedVoteInfo is encoded at the beginning
		bz := req.Txs[0]
		if err := extCommitInfo.Unmarshal(bz); err != nil {
			logger.Error("Error occurred while decoding ExtendedCommitInfo", "error", err)
			// abnormal behavior since the block got >2/3 pre-votes, so the special tx should have been added
			return nil, errors.New("error occurred while decoding ExtendedCommitInfo, they should have be encoded in the beginning of txs slice")
		}

		dummyVoteExt, err := GetDummyNonRpVoteExtension(req.Height, ctx.ChainID())
		if err != nil {
			logger.Error("Error occurred while getting dummy vote extension", "error", err)
			return nil, err
		}

		nonRpVoteExt := dummyVoteExt

		// Build the milestone proposition before any side-tx work. Side-tx L1 calls can take
		// the whole budget, so the proposition (which only reads Bor and committed state) goes
		// first and side txs get the time left.
		// Only the proposition moves here: the VE is still assembled after the side-tx loop,
		// because a checkpoint YES changes nonRpVoteExt and its final bytes are bound into
		// NonRpExtensionHash. ctx is the clean (pre-loop) deadline context.
		txs := req.Txs[1:]
		inputs := app.sideTxInputs(txs)
		milestoneProp := app.buildMilestoneProposition(ctx, req.Height, budgetActive, inputs.count > 0, deadline, startTime, logger)
		if budgetActive {
			// Budget already used when side-tx work starts (mostly Bor RPC for the proposition).
			metrics.RecordExtendVoteElapsed("post_milestone", startTime)
		}

		// Side-tx work (prefetch included) ends at sideTxDeadline, well before the budget, so the
		// precommit leaves in time even when L1 is slow.
		if budgetActive && extendVoteCaller != nil {
			app.pruneVoteReadRetries(ctx, extendVoteCaller)
			app.refreshPendingAck(ctx, extendVoteCaller)
		}
		sideCtx, sideTxDeadline, sideCancel := app.prepareSideTxWork(ctx, inputs, budgetActive, milestoneProp != nil, startTime, deadline, logger)
		defer sideCancel()

		skippedAfterWindow := 0

		// decode txs and execute side txs
		for _, rawTx := range txs {
			if budgetActive {
				metrics.RecordExtendVoteElapsed("side_tx_loop", startTime)
				if !time.Now().Before(sideTxDeadline.Add(sideTxAfterWindow)) {
					metrics.RecordExtendVoteBudgetExhausted("side_tx_loop")
					logger.Warn("extend vote budget exhausted, returning partial response",
						"processed_side_handlers", len(sideTxRes),
						"elapsed", time.Since(startTime))
					break
				}
			}
			// create a cache wrapped context for stateless execution
			sideCtx, _ = app.cacheTxContext(sideCtx)
			tx, err := app.TxDecode(rawTx)
			if err != nil {
				// This tx comes from a block that has already been pre-voted by >2/3 of the voting power, so this should never happen
				return nil, fmt.Errorf("error occurred while decoding tx bytes in ExtendVoteHandler. Error: %w", err)
			}

			// messages represent the side txs (operations performed by modules using the VEs mechanism)
			// e.g. bor, checkpoint, clerk, milestone, stake and topup
			messages := tx.GetMsgs()
			for _, msg := range messages {
				// get the right module's side handler for the message
				sideHandler := app.sideTxCfg.GetSideHandler(msg)
				if sideHandler == nil {
					logger.Debug("No side handler found for the message", "msg", msg)
					continue
				}

				// execute the side handler to collect the votes from the validators
				res := sideHandler(sideCtx, msg)

				// The window closed while this handler waited on L1: its NO may only mean "too
				// slow", so leave the tx unvoted instead of voting against it, and go on with the
				// next txs (those already in the receipt store still get their vote). A YES stays.
				if budgetActive && res != sidetxs.Vote_VOTE_YES && sideCtx.Context().Err() != nil {
					metrics.RecordExtendVoteBudgetExhausted("side_tx_window")
					skippedAfterWindow++
					continue
				}

				if res == sidetxs.Vote_VOTE_YES && checkpointTypes.IsCheckpointMsg(msg) {
					checkpointMsg, ok := msg.(*checkpointTypes.MsgCheckpoint)
					if !ok {
						logger.Warn("ExtendVoteHandler: type mismatch for MsgCheckpoint")
						continue
					}

					nonRpVoteExt = packExtensionWithVote(app.checkpointSignBytes(ctx, req.Height, checkpointMsg))
				} else if signBytes := app.CheckpointKeeper.ResignBytes(ctx, msg); res == sidetxs.Vote_VOTE_YES && signBytes != nil {
					nonRpVoteExt = packExtensionWithVote(signBytes)
				}

				// add the side handler results (YES/NO/UNSPECIFIED votes) to the side tx response
				txHash := cmtTypes.Tx(rawTx).Hash()
				logger.Debug("Adding vote extension", "txHash", txHash, "blockHeight", req.Height, "blockHash", req.Hash, "vote", res)
				ve := sidetxs.SideTxResponse{
					TxHash: txHash,
					Result: res,
				}
				sideTxRes = append(sideTxRes, ve)

				if len(sideTxRes) == maxSideTxResponsesCount {
					break
				}
			}

			if len(sideTxRes) == maxSideTxResponsesCount {
				break
			}
		}

		if skippedAfterWindow > 0 {
			metrics.RecordExtendVoteBudgetExhausted("side_tx_loop")
			logger.Warn("extend vote budget exhausted, returning partial response",
				"unvoted_side_handlers", skippedAfterWindow,
				"processed_side_handlers", len(sideTxRes),
				"elapsed", time.Since(startTime))
		}

		vt := sidetxs.VoteExtension{
			NonRpExtensionHash:   nonRpExtensionHash(req.Height, nonRpVoteExt),
			BlockHash:            voteExtensionBlockHash(req.Height, req.Hash),
			SideTxResponses:      sideTxRes,
			MilestoneProposition: milestoneProp,
		}
		if !helper.IsPurley(req.Height) {
			vt.Height = req.Height
		}

		bz, err = vt.Marshal()
		if err != nil {
			logger.Error("Error occurred while marshalling the VoteExtension in ExtendVoteHandler", "error", err)
			return nil, err
		}

		if !helper.IsPurley(req.Height) {
			if err := validateNonRpVoteExtensionData(ctx, req.Height, nonRpVoteExt, app.ChainManagerKeeper, app.CheckpointKeeper,
				app.caller); err != nil {
				logger.Warn("Error occurred while validating non-rp vote extension", "error", err)
			}
		}

		return &abci.ResponseExtendVote{VoteExtension: bz, NonRpExtension: nonRpVoteExt}, nil
	}
}

// buildMilestoneProposition generates and locally validates this validator's milestone
// proposition for the vote at height. It returns nil when there is nothing to propose,
// generation fails, the proposition is invalid, or the ExtendVote budget is already spent.
// It never fails the vote: a validator still takes part in consensus without a proposition.
//
// When side txs wait for votes, the proposition stops at milestoneWithSideTxsBudget (half of
// the budget), so a slow Bor cannot leave them with no vote. Mainnet generation takes a few
// milliseconds. With no side txs it keeps the whole budget.
func (app *HeimdallApp) buildMilestoneProposition(ctx sdk.Context, height int64, budgetActive, hasSideTxs bool, deadline, startTime time.Time, logger log.Logger) *milestoneTypes.MilestoneProposition {
	if budgetActive {
		metrics.RecordExtendVoteElapsed("pre_milestone", startTime)
		if !time.Now().Before(deadline) {
			metrics.RecordExtendVoteBudgetExhausted("pre_milestone")
			logger.Warn("extend vote budget exhausted before milestone proposition, skipping",
				"elapsed", time.Since(startTime))
			return nil
		}
	}

	getBlockAuthor := func(ctx sdk.Context, blockNumber uint64) ([]common.Address, error) {
		return app.BorKeeper.GetProducersByBlockNumber(ctx, blockNumber)
	}

	// Gate fork-specific proposition fields at the authenticated height, as VerifyVoteExtension does.
	milestoneCtx := ctx.WithBlockHeight(height)
	if budgetActive && hasSideTxs {
		// The proposition runs before the side-tx loop: keep the rest of the budget for side txs.
		mCtx, mCancel := context.WithDeadline(milestoneCtx.Context(), startTime.Add(milestoneWithSideTxsBudget))
		defer mCancel()
		milestoneCtx = milestoneCtx.WithContext(mCtx)
	}

	genStart := time.Now()
	milestoneProp, err := milestoneAbci.GenMilestoneProposition(milestoneCtx, &app.BorKeeper, &app.MilestoneKeeper, app.caller, getBlockAuthor)
	metrics.RecordMilestoneGenerationDuration(genStart)
	if err != nil {
		if errors.Is(err, milestoneAbci.ErrNoNewHeadersFound) {
			metrics.RecordMilestoneNoNewHeaders()
			logger.Debug("No new headers found for generating milestone proposition, continuing without it")
		} else {
			logger.Warn("Error occurred while generating milestone proposition", "error", err)
		}
		return nil
	}
	if milestoneProp == nil {
		return nil
	}

	if err := milestoneAbci.ValidateMilestoneProposition(milestoneCtx, &app.MilestoneKeeper, milestoneProp); err != nil {
		logger.Warn("Invalid milestone proposition generated",
			"startBlock", milestoneProp.StartBlockNumber,
			"endBlock", milestoneProp.StartBlockNumber+uint64(len(milestoneProp.BlockHashes)-1),
			"blockHashes", strutil.HashesToString(milestoneProp.BlockHashes),
			"error", err,
		)
		// We don't want to halt consensus because of an invalid milestone proposition
		return nil
	}

	logger.Info("Generated a new milestone proposition",
		"startBlock", milestoneProp.StartBlockNumber,
		"endBlock", milestoneProp.StartBlockNumber+uint64(len(milestoneProp.BlockHashes)-1),
		"blockHashes", strutil.HashesToString(milestoneProp.BlockHashes),
	)

	return milestoneProp
}

// VerifyVoteExtensionHandler performs some sanity checks on the VE received from other validators
func (app *HeimdallApp) VerifyVoteExtensionHandler() sdk.VerifyVoteExtensionHandler {
	return func(ctx sdk.Context, req *abci.RequestVerifyVoteExtension) (*abci.ResponseVerifyVoteExtension, error) {
		if helper.IsPurley(req.Height) {
			return verifyVoteEnvelope(req), nil
		}
		startTime := time.Now()
		defer metrics.RecordABCIHandlerDuration(metrics.VerifyVoteExtensionDuration, startTime)

		logger := app.Logger()
		logger.Debug("Verifying vote extension", "height", ctx.BlockHeight())

		// check if VEs are enabled
		if err := checkIfVoteExtensionsDisabled(ctx, req.Height); err != nil {
			return nil, err
		}

		ac := address.NewHexCodec()
		valAddr, err := ac.BytesToString(req.ValidatorAddress)
		if err != nil {
			return nil, err
		}

		// Bound the extension size before the strict field scan and unmarshal below, both of which
		// materialize the full payload. maxVESize is the absolute per-validator ceiling that
		// filterVoteExtensions clamps the dynamic limit to, so a valid extension never exceeds it.
		// Gated: pre-gate nodes accept oversized extensions, so enabling the reject is a coordinated
		// consensus change rather than an instant per-upgrade one.
		if helper.IsKarwar(req.Height) && len(req.VoteExtension) > maxVESize {
			metrics.RecordVoteExtensionRejected("oversized")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected+" vote extension exceeds max size", "validator", valAddr, "size", len(req.VoteExtension), "max", maxVESize)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		if err := rejectVoteEnvelopeFields(req.VoteExtension, req.Height); err != nil {
			metrics.RecordVoteExtensionRejected("unknown_fields")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected+" Error while checking unknown fields in VoteExtension", "validator", valAddr, "error", err)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		var voteExtension sidetxs.VoteExtension
		if err := proto.Unmarshal(req.VoteExtension, &voteExtension); err != nil {
			metrics.RecordVoteExtensionRejected("unmarshal_failed")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected+" Error while unmarshalling VoteExtension", "validator", valAddr, "error", err)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		// ensure block height and hash match
		if req.Height != voteExtension.Height {
			metrics.RecordVoteExtensionRejected("height_mismatch")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected, "block height", req.Height, "consolidatedSideTxResponse height", voteExtension.Height, "validator", valAddr)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		if !bytes.Equal(req.Hash, voteExtension.BlockHash) {
			metrics.RecordVoteExtensionRejected("hash_mismatch")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected, "block hash", common.Bytes2Hex(req.Hash), "consolidatedSideTxResponse blockHash", common.Bytes2Hex(voteExtension.BlockHash), "validator", valAddr)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		// check for duplicate votes
		txHash, err := validateSideTxResponses(voteExtension.SideTxResponses)
		if err != nil {
			metrics.RecordVoteExtensionRejected("invalid_side_tx_responses")
			logger.Error(heimdallTypes.ErrAlertVoteExtensionRejected, "validator", valAddr, "tx hash", common.Bytes2Hex(txHash), "error", err)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		if err := validateNonRpVoteExtensionData(ctx, req.Height, req.NonRpVoteExtension, app.ChainManagerKeeper, app.CheckpointKeeper, app.caller); err != nil {
			// VerifyVoteExtension preserves the pre-Zurich ErrFailedToQueryBor tolerance to keep per-validator VE acceptance live during Bor outages.
			tolerateBorErr := errors.Is(err, borTypes.ErrFailedToQueryBor) ||
				(helper.IsZurichHardfork(req.Height) && errors.Is(err, borTypes.ErrBorBlockNotFound))
			if helper.IsPhuketHardfork(req.Height) && !tolerateBorErr {
				metrics.RecordVoteExtensionRejected("nonrp_rejected")
				logger.Error(heimdallTypes.ErrAlertNonRpVoteExtensionRejected, "validator", valAddr, "error", err)
				return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
			}
			logger.Warn("non-rp vote extension validation failed, accepting due to bor query error", "validator", valAddr, "error", err)
		}

		// Gate fork-specific fields at the authenticated vote-extension height, not an ambient context
		// height. BaseApp currently sets ctx.BlockHeight() to req.Height, but keeping the basis explicit
		// avoids ambiguity at the activation boundary and for direct handler callers.
		milestoneCtx := ctx.WithBlockHeight(voteExtension.Height)
		if err := milestoneAbci.ValidateMilestoneProposition(milestoneCtx, &app.MilestoneKeeper, voteExtension.MilestoneProposition); err != nil {
			metrics.RecordVoteExtensionRejected("milestone_proposition_rejected")
			logger.Error(heimdallTypes.ErrAlertMilestonePropositionVoteExtensionRejected, "validator", valAddr, "error", err)
			return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_REJECT}, nil
		}

		return &abci.ResponseVerifyVoteExtension{Status: abci.ResponseVerifyVoteExtension_ACCEPT}, nil
	}
}

// PreBlocker application updates every pre-block
func (app *HeimdallApp) PreBlocker(ctx sdk.Context, req *abci.RequestFinalizeBlock) (*sdk.ResponsePreBlock, error) {
	startTime := time.Now()
	defer metrics.RecordABCIHandlerDuration(metrics.PreBlockerDuration, startTime)

	logger := app.Logger()

	// handle the case when the VEs are disabled starting from the next block
	if err := checkIfVoteExtensionsDisabled(ctx, req.Height+1); err != nil {
		return nil, err
	}

	milestoneDeletionHeight := helper.GetMilestoneDeletionHeight()
	if req.Height == milestoneDeletionHeight && milestoneDeletionHeight != -1 {
		// Delete faulty milestone if exists.
		milestoneNumber := helper.GetFaultyMilestoneNumber()
		milestone, err := app.MilestoneKeeper.GetMilestoneByNumber(ctx, milestoneNumber)
		if err != nil {
			logger.Warn("Error occurred while getting milestone by number", "error", err, "milestoneNumber", milestoneNumber)
		}
		if milestone != nil {
			if app.MilestoneKeeper.IsFaultyMilestone(*milestone) {
				if err := app.MilestoneKeeper.DeleteMilestone(ctx, milestoneNumber); err != nil {
					logger.Warn("Error occurred while deleting milestone", "error", err, "milestoneNumber", milestoneNumber)
				}
			}
		}
		logger.Info("Deleted milestone matching target condition", "milestone", milestoneNumber)
	}

	if err := app.normalizeCancelCharge(ctx, req.Height); err != nil {
		return nil, err
	}

	// Process pending visibility events from the previous block before new side txs are processed.
	// This assigns visibility_height = currentBlockHeight to events stored in the prior block.
	// This runs before PostHandlers add new events to the pending list, ensuring a clean
	// one-block delay: events stored in block H get visibility_height = H+1.
	// The visibility_height only becomes part of the committed state when this block commits.
	// Errors are propagated: ProcessPendingVisibilityEvents performs multiple keeper
	// writes per event, and a mid-loop failure would commit partial state, permanently
	// breaking the one-block-delay invariant for the affected events.
	if helper.IsZurichHardfork(req.Height) {
		if err := app.ClerkKeeper.ProcessPendingVisibilityEvents(ctx); err != nil {
			logger.Error("Error processing pending visibility events", "error", err, "height", req.Height)
			return nil, err
		}
		if err := app.ClerkKeeper.StoreBlockTime(ctx); err != nil {
			logger.Error("Error storing block time", "error", err, "height", req.Height)
			return nil, err
		}
	}

	// Extract ExtendedVoteInfo encoded at the beginning of txs bytes
	extCommitInfo := new(abci.ExtendedCommitInfo)

	// req.Txs must have non-zero length
	if len(req.Txs) == 0 {
		logger.Error("Unexpected behavior, no txs found in the pre-blocker", "height", req.Height)
		return nil, fmt.Errorf("no txs found in the pre-blocker at height %d", req.Height)
	}

	bz := req.Txs[0]
	if err := extCommitInfo.Unmarshal(bz); err != nil {
		logger.Error("Error occurred while unmarshalling ExtendedCommitInfo", "error", err)
		return nil, err
	}

	extVoteInfo := extCommitInfo.Votes

	// handle the case when the VEs are enabled at the initial height
	if req.Height <= retrieveVoteExtensionsEnableHeight(ctx) {
		if len(extVoteInfo) != 0 {
			logger.Error("Unexpected behavior, non-empty VEs found in the initial height's pre-blocker", "height", req.Height)
			return nil, errors.New("non-empty VEs found in the initial height's pre-blocker")
		}
		return app.ModuleManager.PreBlock(ctx)
	}

	// Fetch txs from block n-1 so that we can match them with the approved txs in block n to execute sideTxs
	lastBlockTxs, err := app.StakeKeeper.GetLastBlockTxs(ctx)
	if err != nil {
		logger.Error("Error occurred while fetching last block txs", "error", err)
		return nil, err
	}
	// update last block txs
	err = app.StakeKeeper.SetLastBlockTxs(ctx, req.Txs[1:])
	if err != nil {
		logger.Error("Error occurred while setting last block txs", "error", err)
		return nil, err
	}

	validatorSet, extVoteInfo, err := app.validatorCommitVotes(ctx, req.Height, extCommitInfo)
	if err != nil {
		return nil, err
	}

	hasMilestone, err := app.MilestoneKeeper.HasMilestone(ctx)
	if err != nil {
		logger.Error("Error occurred while checking for the last milestone", "error", err)
		return nil, err
	}

	var lastEndBlock *uint64 = nil
	var lastEndHash []byte
	if hasMilestone {
		lastMilestone, err := app.MilestoneKeeper.GetLastMilestone(ctx)
		if err != nil {
			logger.Error("Error occurred while fetching the last milestone", "error", err)
			return nil, err
		}
		lastEndBlock = &lastMilestone.EndBlock
		lastEndHash = lastMilestone.Hash
	}

	totalVotingPower := validatorSet.GetTotalVotingPower()
	majorityVP := totalVotingPower*2/3 + 1

	majorityMilestone, aggregatedProposers, proposer, supportingValidatorIDs, err := milestoneAbci.GetMajorityMilestoneProposition(
		ctx,
		validatorSet,
		extVoteInfo,
		majorityVP,
		logger,
		lastEndBlock,
		lastEndHash,
	)
	if err != nil {
		logger.Error("Error occurred while getting majority milestone proposition", "error", err)
		return nil, err
	}

	isValidMilestone := false
	if majorityMilestone != nil {
		var lastSpanHeimdallBlock uint64
		if helper.IsRio(majorityMilestone.StartBlockNumber) {
			lastSpanHeimdallBlock, err = app.BorKeeper.GetLastSpanBlock(ctx)
			if err != nil {
				logger.Warn("Error occurred while getting last span block", "error", err)
			}
		}

		// FinalizeBlock at H consumes the extended commit produced at H-1. Revalidate the majority
		// proposition against that vote-extension height so the Ithaca boundary matches VerifyVoteExtension,
		// PrepareProposal, and ProcessProposal.
		milestoneCtx := ctx.WithBlockHeight(req.Height - 1)
		if err := milestoneAbci.ValidateMilestoneProposition(milestoneCtx, &app.MilestoneKeeper, majorityMilestone); err != nil {
			logger.Warn("Invalid milestone proposition", "error", err, "height", req.Height, "majorityMilestone", majorityMilestone)
			// We don't want to halt consensus because of an invalid majority milestone proposition
			metrics.RecordMilestoneMajorityCommitSuppressed("validate_failed")
		} else if helper.IsRio(majorityMilestone.StartBlockNumber) && ctx.BlockHeight() == int64(lastSpanHeimdallBlock)+1 {
			logger.Info("Last span was created in the previous block, skipping milestone addition", "lastSpanHeimdallBlock", lastSpanHeimdallBlock, "currentBlock", ctx.BlockHeight())
			metrics.RecordMilestoneMajorityCommitSuppressed("rio_last_span_same_block")
		} else {
			logger.Info("2/3rd majority reached on milestone proposition",
				"startBlock", majorityMilestone.StartBlockNumber,
				"endBlock", majorityMilestone.StartBlockNumber+uint64(len(majorityMilestone.BlockHashes)-1),
				"blockHashes", strutil.HashesToString(majorityMilestone.BlockHashes),
			)
			metrics.RecordMilestoneMajorityFound("two_thirds")
			isValidMilestone = true
		}
	}

	if isValidMilestone {
		params, err := app.ChainManagerKeeper.GetParams(ctx)
		if err != nil {
			logger.Error("Error occurred while getting chain manager params", "error", err)
			return nil, err
		}

		addMilestoneCtx, msCache := app.cacheTxContext(ctx)

		if err := app.MilestoneKeeper.AddMilestone(addMilestoneCtx, milestoneTypes.Milestone{
			Proposer:        proposer,
			Hash:            majorityMilestone.BlockHashes[len(majorityMilestone.BlockHashes)-1],
			StartBlock:      majorityMilestone.StartBlockNumber,
			EndBlock:        majorityMilestone.StartBlockNumber + uint64(len(majorityMilestone.BlockHashes)-1),
			BorChainId:      params.ChainParams.BorChainId,
			MilestoneId:     common.Bytes2Hex(aggregatedProposers),
			Timestamp:       uint64(ctx.BlockTime().Unix()),
			TotalDifficulty: majorityMilestone.BlockTds[len(majorityMilestone.BlockHashes)-1],
		}); err != nil {
			logger.Error("Error occurred while adding milestone", "error", err)
			return nil, err
		}

		lastSpan, err := app.BorKeeper.GetLastSpan(ctx)
		if err != nil {
			logger.Error("Error occurred while fetching the last span", "error", err)
			return nil, err
		}

		if helper.IsRio(lastSpan.StartBlock + 1) {
			err = app.MilestoneKeeper.SetLastMilestoneBlock(addMilestoneCtx, uint64(ctx.BlockHeight()))
			if err != nil {
				logger.Error("Error while setting last milestone block in store", "err", err)
				return nil, err
			}

			err = app.BorKeeper.UpdateValidatorPerformanceScore(addMilestoneCtx, supportingValidatorIDs, uint64(len(majorityMilestone.BlockHashes)))
			if err != nil {
				logger.Error("Error occurred while updating validator performance score", "error", err)
				return nil, err
			}

			if err := app.updateBlockProducerStatus(addMilestoneCtx, supportingValidatorIDs); err != nil {
				logger.Error("Error occurred while updating block producer status", "error", err)
				return nil, err
			}
		}

		if err := app.afterMilestone(addMilestoneCtx, majorityMilestone, lastSpan, supportingValidatorIDs); err != nil {
			return nil, err
		}
		msCache.Write()
	} else {
		// If we can't reach the 2/3 majority, we need to check if there is at least 1/3 of the voting power supporting a new milestone
		minMajorityVP := totalVotingPower/3 + 1

		pendingMilestone, _, _, _, err := milestoneAbci.GetMajorityMilestoneProposition(
			ctx,
			validatorSet,
			extVoteInfo,
			minMajorityVP,
			logger,
			lastEndBlock,
			lastEndHash,
		)
		if err != nil {
			logger.Error("Error occurred while getting 33% majority milestone proposition", "error", err)
			return nil, err
		}

		if pendingMilestone == nil {
			logger.Debug("No milestone proposition majority found, checking for span rotation")
			if err := app.checkAndRotateCurrentSpan(ctx); err != nil {
				return nil, err
			}
		} else {
			metrics.RecordMilestoneMajorityFound("one_third")
			if err := app.handlePendingMilestone(ctx, pendingMilestone, validatorSet, extVoteInfo, minMajorityVP); err != nil {
				return nil, err
			}
		}
	}

	// tally votes
	approvedTxs, _, _, err := tallyVotes(extVoteInfo, logger, validatorSet, req.Height)
	if err != nil {
		logger.Error("Error occurred while tallying votes", "error", err)
		return nil, err
	}

	approvedTxsMap := make(map[string]bool)
	for _, tx := range approvedTxs {
		approvedTxsMap[common.Bytes2Hex(tx)] = true
	}

	txs := lastBlockTxs.Txs

	var checkpointTxHash string
	majorityExt, err := getMajorityNonRpVoteExtension(ctx, extVoteInfo, validatorSet, logger)
	if err != nil {
		if helper.IsPhuketHardfork(req.Height) {
			// If we can't get a VE with >2/3 VP, skip checkpoint signature storage.
			logger.Warn("Could not get majority non-rp vote extension, skipping checkpoint signature storage", "error", err)
		} else {
			logger.Error("Error occurred while getting majority non-rp vote extension", "error", err)
			return nil, err
		}
	} else if len(majorityExt) < 2 {
		// Guard against a nil or too-short slice from getMajorityNonRpVoteExtension.
		logger.Debug("Majority non-rp vote extension too short, skipping checkpoint signature storage",
			"len", len(majorityExt))
	} else {
		checkpointTxHash = app.finishedCheckpointTx(ctx, req.Height, txs, majorityExt)
		if checkpointTxHash == "" {
			// majority VE doesn't match any checkpoint tx in the block, or we're using a dummy VE
			logger.Debug("Majority non-rp vote extension does not match any checkpoint tx in block, skipping signature storage")
		} else if approvedTxsMap[checkpointTxHash] {
			signatures := getCheckpointSignatures(req.Height, majorityExt, extVoteInfo)
			if err := app.CheckpointKeeper.SetCheckpointSignaturesTxHash(ctx, checkpointTxHash); err != nil {
				logger.Error("Error occurred while setting checkpoint signatures tx hash", "error", err)
				return nil, err
			}
			if err := app.CheckpointKeeper.SetCheckpointSignatures(ctx, signatures); err != nil {
				logger.Error("Error occurred while setting checkpoint signatures", "error", err)
				return nil, err
			}
		}
	}

	// execute side txs
	for _, rawTx := range txs {
		decodedTx, err := app.TxDecode(rawTx)
		if err != nil {
			logger.Error("Error occurred while decoding tx bytes", "error", err)
			return nil, err
		}

		var txBytes cmtTypes.Tx = rawTx
		txHash := common.Bytes2Hex(txBytes.Hash())

		if approvedTxsMap[txHash] {
			// execute post-handlers for the approved side txs
			msgs := decodedTx.GetMsgs()
			executedPostHandlers := 0
			for _, msg := range msgs {
				if checkpointTypes.CarriesCheckpointSignatures(msg) && checkpointTxHash != txHash {
					logger.Debug("Skipping checkpoint message since it is not the one that generated the signatures", "msg", msg)
					continue
				}

				postHandler := app.sideTxCfg.GetPostHandler(msg)
				if postHandler != nil {
					// Create a new context based off of the existing context with a cache wrapped
					// multi-store in case message processing fails.
					postHandlerCtx, msCache := app.cacheTxContext(ctx)
					postHandlerCtx = postHandlerCtx.WithTxBytes(txBytes.Hash())
					err = postHandler(postHandlerCtx, msg, sidetxs.Vote_VOTE_YES)
					if err == nil {
						msCache.Write()
					} else {
						logger.Warn("Error occurred while executing post handler", "error", err, "msg", msg)
					}

					executedPostHandlers++
				}

				// make sure only one post handler is executed
				if executedPostHandlers > 0 {
					logger.Debug("One post handler already executed, skipping others", "msg", msg.String())
					break
				}
			}

		}
	}

	// set the block proposer
	addr, err := sdk.HexifyAddressBytes(req.ProposerAddress)
	if err != nil {
		return nil, err
	}

	account, err := sdk.AccAddressFromHex(addr)
	if err != nil {
		return nil, err
	}
	err = app.AccountKeeper.SetBlockProposer(ctx, account)
	if err != nil {
		app.Logger().Error("Error while setting the block proposer", "error", err)
		return nil, err
	}

	return app.ModuleManager.PreBlock(ctx)
}

// checkpointSignBytes returns the bytes validators sign for a checkpoint transaction in the block
// at txHeight. If the Polygon stake list cannot be read they sign the checkpoint's own fields,
// which no one else signs from the native staking fork, so the checkpoint is proposed again.
func (app *HeimdallApp) checkpointSignBytes(ctx sdk.Context, txHeight int64, msg *checkpointTypes.MsgCheckpoint) []byte {
	signBytes, err := app.CheckpointKeeper.CheckpointSignBytes(ctx, txHeight, msg)
	if err != nil {
		app.Logger().Error("Error occurred while building the checkpoint sign bytes", "error", err)
		return msg.GetSideSignBytes()
	}

	return signBytes
}

// finishedCheckpointTx returns the hash of the transaction in the previous block whose checkpoint
// most of the voting power signed, new or signed again, or "" when there is none. What the
// signers hold of Ethereum's count is not looked at here: the checkpoint module keeps a
// checkpoint that falls short of it (see recordSignedCheckpoint).
func (app *HeimdallApp) finishedCheckpointTx(ctx sdk.Context, height int64, txs [][]byte, majorityExt []byte) string {
	// the transactions were voted on at the previous height
	txHeight := height - 1
	// the first byte of the extension is the vote
	txHash := findCheckpointTx(txs, majorityExt[1:], app, func(msg *checkpointTypes.MsgCheckpoint) []byte {
		return app.checkpointSignBytes(ctx, txHeight, msg)
	}, app.Logger())
	if txHash == "" && helper.IsNativeStaking(txHeight) {
		return app.resignTx(ctx, txs, majorityExt[1:])
	}

	return txHash
}

// resignTx returns the hash of the transaction in the previous block that had a waiting
// checkpoint signed again with the given bytes, or "" when there is none. Its signatures add to
// the ones the checkpoint has, so they need no majority of their own on Ethereum.
func (app *HeimdallApp) resignTx(ctx sdk.Context, txs [][]byte, signed []byte) string {
	for _, rawTx := range txs {
		tx, err := app.TxDecode(rawTx)
		if err != nil {
			continue
		}
		for _, msg := range tx.GetMsgs() {
			if signBytes := app.CheckpointKeeper.ResignBytes(ctx, msg); signBytes != nil && bytes.Equal(signBytes, signed) {
				return common.Bytes2Hex(cmtTypes.Tx(rawTx).Hash())
			}
		}
	}

	return ""
}

// afterMilestone runs what follows from an added milestone: its votes count towards the
// participation report, and a future span is added when one is due.
func (app *HeimdallApp) afterMilestone(ctx sdk.Context, milestone *milestoneTypes.MilestoneProposition, lastSpan borTypes.Span, supporters map[uint64]struct{}) error {
	if err := app.recordMilestoneVotes(ctx, milestone, supporters); err != nil {
		return err
	}

	return app.checkAndAddFutureSpan(ctx, milestone, lastSpan, supporters)
}

// recordMilestoneVotes counts an added milestone and its supporters towards the participation
// report that Bor delivers to the Polygon distributor. It does nothing before the native staking
// fork.
func (app *HeimdallApp) recordMilestoneVotes(ctx sdk.Context, milestone *milestoneTypes.MilestoneProposition, supporters map[uint64]struct{}) error {
	if !helper.IsNativeStaking(ctx.BlockHeight()) {
		return nil
	}

	endBlock := milestone.StartBlockNumber + uint64(len(milestone.BlockHashes)-1)

	return app.StakeKeeper.RecordMilestoneVotes(ctx, milestone.StartBlockNumber, endBlock, supporters)
}

func (app *HeimdallApp) updateBlockProducerStatus(ctx sdk.Context, supportingProducerIDs map[uint64]struct{}) error {
	if err := app.BorKeeper.UpdateLatestActiveProducer(ctx, supportingProducerIDs); err != nil {
		app.Logger().Error("Error occurred while updating latest active producer", "error", err)
		return err
	}

	if err := app.BorKeeper.ClearLatestFailedProducer(ctx); err != nil {
		app.Logger().Error("Error occurred while clearing latest failed producer", "error", err)
		return err
	}

	return nil
}

func (app *HeimdallApp) checkAndAddFutureSpan(ctx sdk.Context, majorityMilestone *milestoneTypes.MilestoneProposition, lastSpan borTypes.Span, supportingValidatorIDs map[uint64]struct{}) error {
	logger := app.Logger()

	if majorityMilestone.StartBlockNumber+uint64(len(majorityMilestone.BlockHashes)-1) >= lastSpan.StartBlock && helper.IsRio(lastSpan.EndBlock+1) {
		logger.Info("New milestone's end block reached or exceeded the last span's start block, creating a new veblop span",
			"lastSpanId", lastSpan.Id,
			"lastSpanStartBlock", lastSpan.StartBlock,
			"lastSpanEndBlock", lastSpan.EndBlock,
			"milestoneStartBlock", majorityMilestone.StartBlockNumber,
			"milestoneEndBlock", majorityMilestone.StartBlockNumber+uint64(len(majorityMilestone.BlockHashes)-1),
		)

		params, err := app.BorKeeper.GetParams(ctx)
		if err != nil {
			logger.Error("Error occurred while getting bor params", "error", err)
			return err
		}

		endBlock := lastSpan.EndBlock + params.SpanDuration

		currentProducer, err := app.BorKeeper.FindCurrentProducerID(ctx, lastSpan.EndBlock)
		if err != nil {
			logger.Error("Error occurred while finding current producer", "error", err)
			return err
		}

		err = app.BorKeeper.AddNewVeBlopSpan(ctx, currentProducer, lastSpan.EndBlock+1, endBlock, lastSpan.BorChainId, supportingValidatorIDs, uint64(ctx.BlockHeight()), borTypes.RoundRobinDefault, nil, true)
		if err != nil {
			// Span creation must never halt milestone commit. The parallel stall-rotation
			// path already logs and continues on this error; mirror it so a transient
			// inability to select a producer (e.g. the candidate set collapsing to the
			// current producer) degrades to a retry at the next boundary instead of a fatal
			// PreBlocker error that wedges every validator. Gated to keep pre-fork replay
			// deterministic.
			if helper.IsKyoto(ctx.BlockHeight()) {
				logger.Warn("Error occurred while adding new veblop span; skipping future span this round", "error", err)
				return nil
			}
			logger.Error("Error occurred while adding new veblop span", "error", err)
			return err
		}

		if err := app.updateBlockProducerStatus(ctx, supportingValidatorIDs); err != nil {
			logger.Error("Error occurred while updating block producer status", "error", err)
			return err
		}
	}

	return nil
}

// checkAndRotateCurrentSpan checks if a new veblop span should be created when no milestone has been proposed for a while.
// This is to ensure liveness and rotate producers.
func (app *HeimdallApp) checkAndRotateCurrentSpan(ctx sdk.Context) error {
	logger := app.Logger()

	hasMilestone, err := app.MilestoneKeeper.HasMilestone(ctx)
	if err != nil {
		logger.Error("Error occurred while checking for the last milestone", "error", err)
		return err
	}

	var lastMilestone *milestoneTypes.Milestone

	if hasMilestone {
		lastMilestone, err = app.MilestoneKeeper.GetLastMilestone(ctx)
		if err != nil {
			logger.Error("Error occurred while fetching the last milestone", "error", err)
			return err
		}
	}

	lastMilestoneBlock, err := app.MilestoneKeeper.GetLastMilestoneBlock(ctx)
	if err != nil {
		logger.Error("Error occurred while fetching the last milestone block", "error", err)
		return err
	}

	if lastMilestoneBlock == 0 {
		lastMilestoneBlock = uint64(ctx.BlockHeight())
	}

	diff := ctx.BlockHeight() - int64(lastMilestoneBlock)

	if lastMilestone != nil && lastMilestoneBlock != 0 && diff > helper.GetChangeProducerThreshold(ctx) && helper.IsRio(lastMilestone.EndBlock+1) {
		logger.Info("Block finalization time is greater than the change producer threshold, creating a new veblop span",
			"lastMilestoneStartBlock", lastMilestone.StartBlock,
			"lastMilestoneEndBlock", lastMilestone.EndBlock,
			"lastMilestoneHeimdallBlock", lastMilestoneBlock,
			"currentBlock", ctx.BlockHeight(),
			"diff", diff,
		)

		addSpanCtx, spanCache := app.cacheTxContext(ctx)

		latestActiveProducer, err := app.BorKeeper.GetLatestActiveProducer(ctx)
		if err != nil {
			logger.Error("Error occurred while getting latest active producer", "error", err)
			return err
		}

		lastSpan, err := app.BorKeeper.GetLastSpan(ctx)
		if err != nil {
			logger.Error("Error occurred while getting last span", "error", err)
			return err
		}

		params, err := app.BorKeeper.GetParams(ctx)
		if err != nil {
			logger.Error("Error occurred while getting bor params", "error", err)
			return err
		}

		endBlock := lastSpan.EndBlock

		for endBlock-lastMilestone.EndBlock > 2*params.SpanDuration {
			endBlock -= params.SpanDuration
		}

		if endBlock <= lastMilestone.EndBlock {
			endBlock = lastSpan.EndBlock
			for endBlock <= lastMilestone.EndBlock {
				endBlock += params.SpanDuration
			}
		}

		currentProducer, err := app.BorKeeper.FindCurrentProducerID(ctx, lastMilestone.EndBlock+1)
		if err != nil {
			logger.Error("Error occurred while finding current producer", "error", err)
			return err
		}

		latestFailedProducer, err := app.BorKeeper.GetLatestFailedProducer(ctx)
		if err != nil {
			logger.Error("Error occurred while getting latest failed producer", "error", err)
			return err
		}

		for producerID := range latestFailedProducer {
			delete(latestActiveProducer, producerID)
		}

		delete(latestActiveProducer, currentProducer)

		err = app.BorKeeper.AddNewVeBlopSpan(addSpanCtx, currentProducer, lastMilestone.EndBlock+1, endBlock, lastMilestone.BorChainId, latestActiveProducer, uint64(ctx.BlockHeight()), borTypes.RoundRobinDefault, nil, false)
		if err != nil {
			logger.Warn("Error occurred while adding new veblop span", "error", err)
		} else {
			// update the last milestone block to a future block height to avoid immediately rotating the span in the next block
			err = app.MilestoneKeeper.SetLastMilestoneBlock(addSpanCtx, uint64(ctx.BlockHeight())+helper.GetSpanRotationBuffer(ctx))
			if err != nil {
				logger.Error("Error occurred while setting last milestone block", "error", err)
				return err
			}

			err = app.BorKeeper.AddLatestFailedProducer(addSpanCtx, currentProducer)
			if err != nil {
				logger.Error("Error occurred while adding latest failed producer", "error", err)
				return err
			}

			// Debounce the pending-stall clock too (fork-gated), so a pending milestone reappearing
			// at the same head doesn't immediately re-rotate the producer we just installed.
			err = app.debouncePendingStallClock(addSpanCtx, uint64(ctx.BlockHeight())+helper.GetSpanRotationBuffer(ctx))
			if err != nil {
				logger.Error("Error occurred while debouncing pending stall clock", "error", err)
				return err
			}

			logger.Info("Span rotated due to the current producer's ineffectiveness", "currentProducerID", currentProducer)
		}

		if err == nil {
			spanCache.Write()
		}
	}
	return nil
}

func (app *HeimdallApp) getValidatorSetForHeight(ctx sdk.Context, height int64) (*stakeTypes.ValidatorSet, error) {
	var (
		validatorSet *stakeTypes.ValidatorSet
		err          error
	)

	// for unit tests and devnets, check whether we are at least 2 heights post the initial height
	// before using the penultimate block validator set
	if height >= helper.GetTallyFixHeight() && height >= helper.GetInitialHeight()+2 {
		// use validator set from 2 blocks ago
		validatorSet, err = getPenultimateBlockValidatorSet(ctx, app.StakeKeeper)
		if err != nil {
			return nil, fmt.Errorf("failed to get penultimate block validator set: %w", err)
		}
	} else {
		// use previous block validator set (legacy behavior)
		validatorSet, err = getPreviousBlockValidatorSet(ctx, app.StakeKeeper)
		if err != nil {
			return nil, fmt.Errorf("failed to get previous block validator set: %w", err)
		}
	}
	return validatorSet, nil
}

// rejectUnknownVoteExtFields checks for unknown fields in the VoteExtension proto message
func rejectUnknownVoteExtFields(bz []byte) error {
	msg := new(sidetxs.VoteExtension)

	var resolver jsonpb.AnyResolver = unknownproto.DefaultAnyResolver{}

	if err := unknownproto.RejectUnknownFieldsStrict(bz, msg, resolver); err != nil {
		return fmt.Errorf("vote extension contains unknown fields/extra bytes: %w", err)
	}

	return nil
}

// prefetchReceiptsTimeout is half of timeout_precommit (1s).
const prefetchReceiptsTimeout = 500 * time.Millisecond

// prefetchReceipts batch-fetches the hashes collected during the initial block scan.
func (app *HeimdallApp) prefetchReceipts(ctx sdk.Context, hashes []common.Hash, logger log.Logger) {
	if len(hashes) == 0 {
		logger.Debug("No L1 tx hashes to prefetch")
		return
	}

	prefetchCtx, cancel := context.WithTimeout(ctx.Context(), prefetchReceiptsTimeout)
	defer cancel()

	helper.PrefetchReceipts(prefetchCtx, app.caller, hashes, logger)

	if prefetchCtx.Err() == context.DeadlineExceeded {
		logger.Error("Receipt prefetch timed out")
	}
}

type voteReceiptInputs struct {
	remaining [][]byte
	count     int
	hashes    []common.Hash
	seen      map[common.Hash]struct{}
}

// The milestone needs only presence. Save the rest of the scan for the available
// side-tx budget. A block without a side message is scanned exactly once.
func (app *HeimdallApp) sideTxInputs(txs [][]byte) *voteReceiptInputs {
	inputs := &voteReceiptInputs{remaining: txs, seen: make(map[common.Hash]struct{})}
	for len(inputs.remaining) > 0 && inputs.count == 0 {
		inputs.scanNext(app)
	}
	return inputs
}

func (inputs *voteReceiptInputs) scanNext(app *HeimdallApp) {
	raw := inputs.remaining[0]
	inputs.remaining = inputs.remaining[1:]
	tx, err := app.TxDecode(raw)
	if err != nil {
		return
	}
	for _, msg := range tx.GetMsgs() {
		if app.sideTxCfg.GetSideHandler(msg) == nil {
			continue
		}
		inputs.count++
		inputs.addHash(msg)
		if inputs.count == maxSideTxResponsesCount {
			inputs.remaining = nil
			return
		}
	}
}

func (inputs *voteReceiptInputs) addHash(msg sdk.Msg) {
	h, ok := extractTxHash(msg)
	if !ok {
		return
	}
	if _, seen := inputs.seen[h]; !seen {
		inputs.seen[h] = struct{}{}
		inputs.hashes = append(inputs.hashes, h)
	}
}

func (inputs *voteReceiptInputs) collect(app *HeimdallApp, deadline time.Time) []common.Hash {
	for len(inputs.remaining) > 0 && (deadline.IsZero() || time.Now().Before(deadline)) {
		inputs.scanNext(app)
	}
	return inputs.hashes
}

func extractTxHash(msg sdk.Msg) (common.Hash, bool) {
	switch m := msg.(type) {
	case *clerkTypes.MsgEventRecord:
		if !verifyHexTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.HexToHash(m.TxHash), true
	case *stakeTypes.MsgValidatorJoin:
		if !verifyTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.BytesToHash(m.TxHash), true
	case *stakeTypes.MsgStakeUpdate:
		if !verifyTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.BytesToHash(m.TxHash), true
	case *stakeTypes.MsgSignerUpdate:
		if !verifyTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.BytesToHash(m.TxHash), true
	case *stakeTypes.MsgValidatorExit:
		if !verifyTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.BytesToHash(m.TxHash), true
	case *topupTypes.MsgTopupTx:
		if !verifyTxHash(m.TxHash) {
			return common.Hash{}, false
		}
		return common.BytesToHash(m.TxHash), true
	default:
		return common.Hash{}, false
	}
}

func verifyTxHash(txHash []byte) bool {
	return len(txHash) == common.HashLength
}

func verifyHexTxHash(hexTxHash string) bool {
	return commonhex.IsValidTxHash(hexTxHash)
}
