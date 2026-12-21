package keeper_test

import (
	"context"
	"errors"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/mock"

	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	cmTypes "github.com/0xPolygon/heimdall-v2/x/chainmanager/types"
	chSim "github.com/0xPolygon/heimdall-v2/x/checkpoint/testutil"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	milestoneTypes "github.com/0xPolygon/heimdall-v2/x/milestone/types"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
)

// fakeMilestoneKeeper is a minimal types.MilestoneKeeper for the guard test.
type fakeMilestoneKeeper struct {
	milestone *milestoneTypes.Milestone
	err       error
}

func (f fakeMilestoneKeeper) GetLastMilestone(_ context.Context) (*milestoneTypes.Milestone, error) {
	return f.milestone, f.err
}

// TestSideHandleMsgCheckpointMilestoneGuard checks that a checkpoint whose end
// block is above the last finalized milestone is not signed. Lugano is
// intentionally not activated here, so the length-window gate stays off and
// only the milestone guard decides the vote.
func (s *KeeperTestSuite) TestSideHandleMsgCheckpointMilestoneGuard() {
	require, keeper, contractCaller := s.Require(), s.checkpointKeeper, s.contractCaller

	validatorSet := stakeSim.GetRandomValidatorSet(2)
	s.stakeKeeper.EXPECT().GetValidatorSet(gomock.Any()).AnyTimes().Return(validatorSet, nil)
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(cmTypes.DefaultParams(), nil)
	s.topupKeeper.EXPECT().GetAllDividendAccounts(gomock.Any()).AnyTimes().Return(chSim.RandDividendAccounts(), nil)

	params, err := keeper.GetParams(s.ctx)
	require.NoError(err)
	chainParams, err := s.cmKeeper.GetParams(s.ctx)
	require.NoError(err)

	dividendAccounts, err := s.topupKeeper.GetAllDividendAccounts(s.ctx)
	require.NoError(err)
	accRootHash, err := hmTypes.GetAccountRootHash(dividendAccounts)
	require.NoError(err)

	// Each case uses a distinct end block so the package-level root-hash cache in
	// IsValidCheckpoint never serves one case's root to another.
	rootHash := chSim.RandomBytes()
	msgFor := func(end uint64) *types.MsgCheckpoint {
		return types.NewMsgCheckpointBlock(
			validatorSet.Proposer.Signer, 0, end, rootHash, accRootHash,
			chainParams.ChainParams.BorChainId,
		)
	}
	mockBorFor := func(end uint64) {
		contractCaller.Mock = mock.Mock{}
		contractCaller.On("CheckIfBlocksExist", mock.Anything, end+chainParams.BorChainTxConfirmations).Return(true, nil)
		contractCaller.On("GetRootHash", mock.Anything, uint64(0), end, params.MaxCheckpointLength).Return(rootHash, nil)
	}

	s.Run("end above last milestone is refused", func() {
		end := 3 * params.AvgCheckpointLength
		keeper.SetMilestoneKeeper(fakeMilestoneKeeper{milestone: &milestoneTypes.Milestone{EndBlock: end - 1}})
		mockBorFor(end)
		require.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(s.ctx, msgFor(end)))
	})

	s.Run("end at the last milestone is signed", func() {
		end := 4 * params.AvgCheckpointLength
		keeper.SetMilestoneKeeper(fakeMilestoneKeeper{milestone: &milestoneTypes.Milestone{EndBlock: end}})
		mockBorFor(end)
		require.Equal(sidetxs.Vote_VOTE_YES, s.sideHandler(s.ctx, msgFor(end)))
	})

	s.Run("end below the last milestone is signed", func() {
		end := 5 * params.AvgCheckpointLength
		keeper.SetMilestoneKeeper(fakeMilestoneKeeper{milestone: &milestoneTypes.Milestone{EndBlock: end + 1000}})
		mockBorFor(end)
		require.Equal(sidetxs.Vote_VOTE_YES, s.sideHandler(s.ctx, msgFor(end)))
	})

	s.Run("no milestone yet leaves the checkpoint untouched", func() {
		end := 6 * params.AvgCheckpointLength
		keeper.SetMilestoneKeeper(fakeMilestoneKeeper{err: milestoneTypes.ErrNoMilestoneFound})
		mockBorFor(end)
		require.Equal(sidetxs.Vote_VOTE_YES, s.sideHandler(s.ctx, msgFor(end)))
	})

	// A generic milestone-read failure (anything other than ErrNoMilestoneFound)
	// must fail closed: the guard cannot confirm the checkpoint is within the
	// finalized range, so it refuses to sign. This locks in the fail-closed
	// contract so a future change that swallows the error and returns nil
	// (allowing the checkpoint) is caught here.
	s.Run("milestone read error fails closed", func() {
		end := 7 * params.AvgCheckpointLength
		keeper.SetMilestoneKeeper(fakeMilestoneKeeper{err: errors.New("milestone store read failed")})
		mockBorFor(end)
		require.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(s.ctx, msgFor(end)))
	})
}
