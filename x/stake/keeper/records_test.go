package keeper_test

import (
	"time"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/golang/mock/gomock"

	"github.com/0xPolygon/heimdall-v2/helper"
	stakeKeeper "github.com/0xPolygon/heimdall-v2/x/stake/keeper"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// allRecordsRequest asks for every record created before the far future.
func allRecordsRequest() *types.QueryRecordListWithTimeRequest {
	return &types.QueryRecordListWithTimeRequest{
		FromId:     1,
		ToTime:     time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		Pagination: query.PageRequest{Limit: 50},
	}
}

func (s *KeeperTestSuite) statusRecords() []types.ValidatorStatusRecord {
	ctx := s.ctx.WithBlockTime(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC))
	res, err := stakeKeeper.NewQueryServer(s.stakeKeeper).GetValidatorStatusRecords(ctx, allRecordsRequest())
	s.Require().NoError(err)

	return res.ValidatorStatus
}

func (s *KeeperTestSuite) participationReports() []types.ParticipationReport {
	ctx := s.ctx.WithBlockTime(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC))
	res, err := stakeKeeper.NewQueryServer(s.stakeKeeper).GetParticipationReports(ctx, allRecordsRequest())
	s.Require().NoError(err)

	return res.ParticipationReports
}

func (s *KeeperTestSuite) TestEndBlockerRecordsValidatorStatus() {
	keeper, req := s.stakeKeeper, s.Require()
	s.checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	const forkHeight = 100
	helper.SetNativeStakingHeight(forkHeight)
	defer helper.SetNativeStakingHeight(0)

	stakeSim.LoadRandomValidatorSet(req, 4, keeper, s.ctx, false, 0, 0)
	set, err := keeper.GetValidatorSet(s.ctx)
	req.NoError(err)
	req.NoError(keeper.UpdatePreviousBlockValidatorSetInStore(s.ctx, set))

	blockTime := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	endBlock := func(height int64) {
		blockTime = blockTime.Add(time.Second)
		_, err := keeper.EndBlocker(s.ctx.WithBlockHeight(height).WithBlockTime(blockTime))
		req.NoError(err)
	}
	status := func(id uint64, inSet bool) types.ValidatorStatus {
		return types.ValidatorStatus{ValidatorId: id, InSet: inSet}
	}

	// before the fork the set is still updated, and no record is created
	raised, err := keeper.GetValidatorFromValID(s.ctx, 1)
	req.NoError(err)
	raised.VotingPower += 5
	req.NoError(keeper.AddValidator(s.ctx, raised))
	updates, err := keeper.EndBlocker(s.ctx.WithBlockHeight(forkHeight - 1).WithBlockTime(blockTime))
	req.NoError(err)
	req.Len(updates, 1)
	req.Empty(s.statusRecords(), "no record is created before the fork")

	endBlock(forkHeight)
	firstRecordTime := blockTime
	req.Equal([]types.ValidatorStatusRecord{{
		Id:         1,
		RecordTime: firstRecordTime,
		Validators: []types.ValidatorStatus{status(1, true), status(2, true), status(3, true), status(4, true)},
	}}, s.statusRecords(), "the first record lists the whole set in validator ID order")

	endBlock(forkHeight + 1)
	req.Len(s.statusRecords(), 1, "a block with no change of membership creates no record")

	// validator 2 loses its power and validator 9 joins in the same block
	leaving, err := keeper.GetValidatorFromValID(s.ctx, 2)
	req.NoError(err)
	leaving.VotingPower = 0
	req.NoError(keeper.AddValidator(s.ctx, leaving))
	joiningKey := secp256k1.GenPrivKey().PubKey()
	joining, err := types.NewValidator(9, 0, 0, 1, 10, joiningKey, joiningKey.Address().String())
	req.NoError(err)
	req.NoError(keeper.AddValidator(s.ctx, *joining))

	endBlock(forkHeight + 2)
	records := s.statusRecords()
	req.Len(records, 2)
	req.Equal(types.ValidatorStatusRecord{
		Id:         2,
		RecordTime: blockTime,
		Validators: []types.ValidatorStatus{status(2, false), status(9, true)},
	}, records[1], "changes in one block share one record")

	// validator 3 changes its signer: the old record leaves the set and the new one enters it
	oldSigner, err := keeper.GetValidatorFromValID(s.ctx, 3)
	req.NoError(err)
	newKey := secp256k1.GenPrivKey().PubKey()
	newSigner, err := types.NewValidator(3, 0, 0, 2, oldSigner.VotingPower, newKey, newKey.Address().String())
	req.NoError(err)
	oldSigner.VotingPower = 0
	req.NoError(keeper.AddValidator(s.ctx, oldSigner))
	req.NoError(keeper.AddValidator(s.ctx, *newSigner))

	endBlock(forkHeight + 3)
	req.Len(s.statusRecords(), 2, "a signer change keeps the validator ID in the set")
}

func (s *KeeperTestSuite) TestRecordMilestoneVotes() {
	keeper, req := s.stakeKeeper, s.Require()
	ctx := s.ctx.WithBlockTime(time.Date(2026, 11, 18, 0, 31, 0, 0, time.UTC))

	// The set is kept in signer order. IDs are handed out against it, so a report that followed
	// the set's order would come out with its validators reversed.
	set := stakeSim.LoadRandomValidatorSet(req, 3, keeper, ctx, false, 0, 0)
	powers := make(map[uint64]int64, 3)
	for i, validator := range set.Validators {
		validator.ValId = uint64(3 - i)
		validator.VotingPower = int64(10 * (i + 1))
		powers[validator.ValId] = validator.VotingPower
		req.NoError(keeper.AddValidator(ctx, *validator))
	}
	req.NoError(keeper.UpdateValidatorSetInStore(ctx, set))

	stake, err := keeper.GetValidatorStake(ctx, 2)
	req.NoError(err)
	stake.PolygonStake, stake.Migrated, stake.Landed = tenthsOfPOL(40), tenthsOfPOL(30), tenthsOfPOL(10)
	req.NoError(keeper.SetValidatorStake(ctx, stake))

	params := types.DefaultParams()
	params.ParticipationReportBlocks = 20
	req.NoError(keeper.SetNativeStakingParams(ctx, params))
	req.Error(keeper.SetNativeStakingParams(ctx, types.Params{}), "invalid parameters are not stored")

	req.NoError(keeper.RecordMilestoneVotes(ctx, 100, 109, map[uint64]struct{}{1: {}, 2: {}}))
	req.NoError(keeper.RecordMilestoneVotes(ctx, 110, 118, map[uint64]struct{}{1: {}, 999: {}}))
	req.Empty(s.participationReports(), "19 blocks do not close a period of 20")

	req.NoError(keeper.RecordMilestoneVotes(ctx, 119, 119, map[uint64]struct{}{2: {}}))

	ethereum := func(id uint64) math.Int { return math.NewInt(powers[id]).Mul(math.NewIntWithDecimal(1, 18)) }
	reports := s.participationReports()
	req.Len(reports, 1)
	report := reports[0]
	req.Equal(uint64(1), report.Id)
	req.Equal(ctx.BlockTime(), report.RecordTime)
	req.Equal([]uint64{100, 119, 3}, []uint64{report.StartBlock, report.EndBlock, report.Milestones})
	req.Len(report.Validators, 3, "one entry per validator in the set, and none for a voter outside it")
	for i, want := range []struct {
		id, voted                    uint64
		ethereum, polygon, inTransit math.Int
	}{
		{1, 2, ethereum(1), math.ZeroInt(), math.ZeroInt()},
		{2, 2, ethereum(2), tenthsOfPOL(40), tenthsOfPOL(20)},
		{3, 0, ethereum(3), math.ZeroInt(), math.ZeroInt()},
	} {
		entry := report.Validators[i]
		req.Equal(want.id, entry.ValidatorId)
		req.Equal(want.voted, entry.MilestonesVoted)
		req.Equal(want.ethereum.String(), entry.EthereumStake.String())
		req.Equal(want.polygon.String(), entry.PolygonStake.String())
		req.Equal(want.inTransit.String(), entry.InTransit.String())
		req.Equal(powers[want.id], entry.VotingPower)
	}

	// the next period starts at its own first milestone and with no votes carried over
	req.NoError(keeper.RecordMilestoneVotes(ctx, 120, 139, map[uint64]struct{}{3: {}}))
	reports = s.participationReports()
	req.Len(reports, 2)
	req.Equal([]uint64{2, 120, 139, 1}, []uint64{reports[1].Id, reports[1].StartBlock, reports[1].EndBlock, reports[1].Milestones})
	req.Equal([]uint64{0, 0, 1}, []uint64{
		reports[1].Validators[0].MilestonesVoted, reports[1].Validators[1].MilestonesVoted, reports[1].Validators[2].MilestonesVoted,
	})

	req.NoError(keeper.RecordMilestoneVotes(ctx, 140, 159, nil))
	reports = s.participationReports()
	req.Len(reports, 3)
	req.Equal(uint64(3), reports[2].Id, "IDs keep going up by one")
}

func (s *KeeperTestSuite) TestRecordMilestoneVotesDefaultPeriod() {
	keeper, req, ctx := s.stakeKeeper, s.Require(), s.ctx
	stakeSim.LoadRandomValidatorSet(req, 2, keeper, ctx, false, 0, 0)

	params, err := keeper.GetNativeStakingParams(ctx)
	req.NoError(err)
	req.Equal(types.DefaultParams(), params)

	req.NoError(keeper.RecordMilestoneVotes(ctx, 1000, 1254, nil))
	req.Empty(s.participationReports(), "255 blocks do not close the default period")

	req.NoError(keeper.RecordMilestoneVotes(ctx, 1255, 1255, nil))
	req.Len(s.participationReports(), 1)
}

// Bor asks for the records created before a cutoff. Until a block later than the cutoff is
// committed the answer is empty, and after that it never changes.
func (s *KeeperTestSuite) TestQueryRecordListsByTime() {
	keeper, req := s.stakeKeeper, s.Require()
	queryServer := stakeKeeper.NewQueryServer(keeper)

	start := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }

	var genesis types.GenesisState
	for id := uint64(1); id <= 4; id++ {
		recordTime := at(int(id) * 10)
		genesis.ValidatorStatusRecords = append(genesis.ValidatorStatusRecords, types.ValidatorStatusRecord{Id: id, RecordTime: recordTime})
		genesis.ParticipationReports = append(genesis.ParticipationReports, types.ParticipationReport{Id: id, RecordTime: recordTime})
	}
	req.NoError(genesis.Validate())
	keeper.InitGenesis(s.ctx, &genesis)

	testCases := []struct {
		name      string
		blockTime time.Time
		fromID    uint64
		toTime    time.Time
		limit     uint64
		want      []uint64
	}{
		{"cutoff after the latest block", at(25), 1, at(26), 50, nil},
		{"cutoff equal to the latest block time", at(25), 1, at(25), 50, nil},
		{"latest block just after the cutoff", at(25).Add(time.Nanosecond), 1, at(25), 50, []uint64{1, 2}},
		{"record created exactly at the cutoff is left out", at(100), 1, at(30), 50, []uint64{1, 2}},
		{"record created just before the cutoff is included", at(100), 1, at(30).Add(time.Nanosecond), 50, []uint64{1, 2, 3}},
		{"from_id skips earlier records", at(100), 3, at(90), 50, []uint64{3, 4}},
		{"from_id past the last record", at(100), 5, at(90), 50, nil},
		{"limit caps the page", at(100), 1, at(90), 2, []uint64{1, 2}},
		{"limit of one", at(100), 2, at(90), 1, []uint64{2}},
		{"cutoff before every record", at(100), 1, at(10), 50, nil},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			ctx := s.ctx.WithBlockTime(tc.blockTime)
			request := &types.QueryRecordListWithTimeRequest{FromId: tc.fromID, ToTime: tc.toTime, Pagination: query.PageRequest{Limit: tc.limit}}

			statusRes, err := queryServer.GetValidatorStatusRecords(ctx, request)
			req.NoError(err)
			req.NotNil(statusRes.ValidatorStatus)
			var statusIDs []uint64
			for _, record := range statusRes.ValidatorStatus {
				statusIDs = append(statusIDs, record.Id)
			}
			req.Equal(tc.want, statusIDs)

			reportsRes, err := queryServer.GetParticipationReports(ctx, request)
			req.NoError(err)
			req.NotNil(reportsRes.ParticipationReports)
			var reportIDs []uint64
			for _, report := range reportsRes.ParticipationReports {
				reportIDs = append(reportIDs, report.Id)
			}
			req.Equal(tc.want, reportIDs)
		})
	}
}

// The scan stops at the first record not created before the cutoff. Record times only go up, so
// nothing after it can qualify.
func (s *KeeperTestSuite) TestQueryRecordListsStopsAtTheCutoff() {
	req := s.Require()
	start := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)

	s.stakeKeeper.InitGenesis(s.ctx, &types.GenesisState{ValidatorStatusRecords: []types.ValidatorStatusRecord{
		{Id: 1, RecordTime: start},
		{Id: 2, RecordTime: start.Add(time.Hour)},
		{Id: 3, RecordTime: start},
	}})

	res, err := stakeKeeper.NewQueryServer(s.stakeKeeper).GetValidatorStatusRecords(
		s.ctx.WithBlockTime(start.Add(2*time.Hour)),
		&types.QueryRecordListWithTimeRequest{FromId: 1, ToTime: start.Add(time.Minute), Pagination: query.PageRequest{Limit: 50}},
	)
	req.NoError(err)
	req.Len(res.ValidatorStatus, 1)
	req.Equal(uint64(1), res.ValidatorStatus[0].Id)
}
