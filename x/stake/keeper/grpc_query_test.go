package keeper_test

import (
	"context"
	"math/big"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/server/api"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/golang/mock/gomock"
	gwruntime "github.com/grpc-ecosystem/grpc-gateway/runtime"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	stakeKeeper "github.com/0xPolygon/heimdall-v2/x/stake/keeper"
	"github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

func (s *KeeperTestSuite) TestHandleQueryCurrentValidatorSet() {
	ctx, keeper, queryClient, require, checkpointKeeper := s.ctx, s.stakeKeeper, s.queryClient, s.Require(), s.checkpointKeeper

	req := &types.QueryCurrentValidatorSetRequest{}
	res, err := queryClient.GetCurrentValidatorSet(ctx, req)

	require.Error(err)

	validatorSet := testutil.LoadRandomValidatorSet(require, 4, keeper, ctx, false, 10, 0)
	checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	req = &types.QueryCurrentValidatorSetRequest{}
	res, err = queryClient.GetCurrentValidatorSet(ctx, req)

	require.NoError(err)
	require.NotNil(res)
	require.True(res.ValidatorSet.Equal(validatorSet))
}

func (s *KeeperTestSuite) TestHandleQuerySigner() {
	ctx, keeper, queryClient, require := s.ctx, s.stakeKeeper, s.queryClient, s.Require()

	req := &types.QuerySignerRequest{
		ValAddress: common.Address{}.String(),
	}

	res, err := queryClient.GetSignerByAddress(ctx, req)
	require.NotNil(err)

	testutil.LoadRandomValidatorSet(require, 4, keeper, ctx, false, 10, 0)

	validators := keeper.GetAllValidators(ctx)

	req = &types.QuerySignerRequest{
		ValAddress: validators[0].Signer,
	}

	res, err = queryClient.GetSignerByAddress(ctx, req)
	require.NoError(err)
	require.True(res.Validator.Equal(validators[0]))
}

func (s *KeeperTestSuite) TestHandleQueryValidator() {
	ctx, keeper, queryClient, require := s.ctx, s.stakeKeeper, s.queryClient, s.Require()

	req := &types.QueryValidatorRequest{
		Id: uint64(0),
	}

	res, err := queryClient.GetValidatorById(ctx, req)
	require.NotNil(err)
	require.Nil(res)

	req = &types.QueryValidatorRequest{
		Id: uint64(1),
	}

	res, err = queryClient.GetValidatorById(ctx, req)
	require.NotNil(err)
	require.Nil(res)

	testutil.LoadRandomValidatorSet(require, 4, keeper, ctx, false, 10, 0)

	validators := keeper.GetAllValidators(ctx)

	req = &types.QueryValidatorRequest{
		Id: validators[0].ValId,
	}

	res, err = queryClient.GetValidatorById(ctx, req)
	require.NoError(err)
	require.True(res.Validator.Equal(validators[0]))
}

func (s *KeeperTestSuite) TestHandleQueryValidatorStatus() {
	ctx, keeper, queryClient, require := s.ctx, s.stakeKeeper, s.queryClient, s.Require()

	testutil.LoadRandomValidatorSet(require, 4, keeper, ctx, false, 10, 0)
	s.checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	validators := keeper.GetAllValidators(ctx)

	req := &types.QueryValidatorStatusRequest{
		ValAddress: validators[0].Signer,
	}
	res, err := queryClient.GetValidatorStatusByAddress(ctx, req)
	require.NoError(err)
	require.NotNil(res)
	require.True(res.IsOld)

	req = &types.QueryValidatorStatusRequest{
		ValAddress: common.Address{}.String(),
	}
	res, err = queryClient.GetValidatorStatusByAddress(ctx, req)
	require.NotNil(err)
	require.Nil(res)
}

func (s *KeeperTestSuite) TestHandleQueryStakingSequence() {
	ctx, keeper, queryClient, require, contractCaller := s.ctx, s.stakeKeeper, s.queryClient, s.Require(), s.contractCaller

	r := rand.New(rand.NewSource(time.Now().UnixNano()))

	chainParams, err := s.cmKeeper.GetParams(ctx)
	require.NoError(err)

	txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}

	logIndex := uint64(simulation.RandIntBetween(r, 0, 100))

	req := &types.QueryStakeIsOldTxRequest{
		TxHash:   TxHash1,
		LogIndex: logIndex,
	}

	sequence := new(big.Int).Mul(txReceipt.BlockNumber, big.NewInt(types.DefaultLogIndexUnit))
	sequence.Add(sequence, new(big.Int).SetUint64(logIndex))

	err = keeper.SetStakingSequence(ctx, sequence.String())
	require.NoError(err)

	contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.BytesToHash(common.FromHex(TxHash1)), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

	res, err := queryClient.IsStakeTxOld(ctx, req)

	require.NoError(err)
	require.NotNil(res)
	require.True(res.IsOld)

	// A log index whose sequence was never stored is reported as not old.
	res, err = queryClient.IsStakeTxOld(ctx, &types.QueryStakeIsOldTxRequest{TxHash: TxHash1, LogIndex: logIndex + 1})
	require.NoError(err)
	require.NotNil(res)
	require.False(res.IsOld)
}

func (s *KeeperTestSuite) TestHandleCurrentQueryProposer() {
	ctx, require, keeper, queryClient := s.ctx, s.Require(), s.stakeKeeper, s.queryClient
	testutil.LoadRandomValidatorSet(require, 4, keeper, ctx, false, 10, 0)
	val := keeper.GetCurrentProposer(ctx)
	req := &types.QueryCurrentProposerRequest{}

	res, err := queryClient.GetCurrentProposer(ctx, req)
	require.NoError(err)
	require.NotNil(res)
	require.NotNil(val)

	require.Equal(res.Validator.Signer, val.Signer)
}

func (s *KeeperTestSuite) TestQueryRecordListsWithTime() {
	ctx, require := s.ctx, s.Require()
	queryServer := stakeKeeper.NewQueryServer(s.stakeKeeper)

	valid := func() *types.QueryRecordListWithTimeRequest {
		return &types.QueryRecordListWithTimeRequest{
			FromId:     1,
			ToTime:     time.Unix(1_800_000_000, 0),
			Pagination: query.PageRequest{Limit: 50},
		}
	}

	testCases := []struct {
		name   string
		mutate func(*types.QueryRecordListWithTimeRequest)
		code   codes.Code
	}{
		{"valid", func(*types.QueryRecordListWithTimeRequest) {}, codes.OK},
		{"smallest limit", func(r *types.QueryRecordListWithTimeRequest) { r.Pagination.Limit = 1 }, codes.OK},
		{"from_id zero", func(r *types.QueryRecordListWithTimeRequest) { r.FromId = 0 }, codes.InvalidArgument},
		{"to_time unset", func(r *types.QueryRecordListWithTimeRequest) { r.ToTime = time.Time{} }, codes.InvalidArgument},
		{"to_time at epoch", func(r *types.QueryRecordListWithTimeRequest) { r.ToTime = time.Unix(0, 0) }, codes.InvalidArgument},
		{"limit zero", func(r *types.QueryRecordListWithTimeRequest) { r.Pagination.Limit = 0 }, codes.InvalidArgument},
		{"limit over the maximum", func(r *types.QueryRecordListWithTimeRequest) { r.Pagination.Limit = 51 }, codes.InvalidArgument},
		{"offset set", func(r *types.QueryRecordListWithTimeRequest) { r.Pagination.Offset = 1 }, codes.InvalidArgument},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			req := valid()
			tc.mutate(req)

			statusRes, err := queryServer.GetValidatorStatusRecords(ctx, req)
			require.Equal(tc.code, status.Code(err))
			if tc.code == codes.OK {
				require.NotNil(statusRes.ValidatorStatus)
				require.Empty(statusRes.ValidatorStatus)
			}

			reportsRes, err := queryServer.GetParticipationReports(ctx, req)
			require.Equal(tc.code, status.Code(err))
			if tc.code == codes.OK {
				require.NotNil(reportsRes.ParticipationReports)
				require.Empty(reportsRes.ParticipationReports)
			}
		})
	}

	_, err := queryServer.GetValidatorStatusRecords(ctx, nil)
	require.Equal(codes.InvalidArgument, status.Code(err))

	_, err = queryServer.GetParticipationReports(ctx, nil)
	require.Equal(codes.InvalidArgument, status.Code(err))
}

// Bor reads both lists over REST with the clerk/time parameters. The status path shares its prefix
// with /stake/validator-status/{val_address}, which must not capture it.
func (s *KeeperTestSuite) TestRecordListsRestRoutes() {
	require := s.Require()

	mux := restGateway()
	require.NoError(types.RegisterQueryHandlerClient(context.Background(), mux, s.queryClient))

	const params = "?from_id=1&to_time=2026-11-18T00:00:00Z&pagination.limit=50"

	for path, body := range map[string]string{
		"/stake/validator-status/time":      `{"validator_status":[]}`,
		"/stake/participation-reports/time": `{"participation_reports":[]}`,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+params, nil))

		require.Equal(http.StatusOK, rec.Code, path)
		require.JSONEq(body, rec.Body.String(), path)
	}
}

// Bor decodes every number from a string and fails its block on a missing amount, so zero values
// must be written out. The shape is the one in polygon-staking-prototype's fixtures/records.json.
func (s *KeeperTestSuite) TestRecordListsRestEncoding() {
	require := s.Require()

	recordTime := time.Date(2026, 11, 18, 0, 30, 0, 0, time.UTC)

	_, marshaler := gwruntime.MarshalerForRequest(restGateway(), httptest.NewRequest(http.MethodGet, "/", nil))

	statusJSON, err := marshaler.Marshal(&types.QueryValidatorStatusRecordsResponse{
		ValidatorStatus: []types.ValidatorStatusRecord{{
			Id:         2,
			RecordTime: recordTime,
			Validators: []types.ValidatorStatus{
				{ValidatorId: 1, InSet: true, AcceptedNonce: 1},
				{ValidatorId: 1000000},
			},
		}},
	})
	require.NoError(err)
	require.JSONEq(`{"validator_status":[{"id":"2","record_time":"2026-11-18T00:30:00Z","validators":[
		{"validator_id":"1","in_set":true,"accepted_nonce":"1"},
		{"validator_id":"1000000","in_set":false,"accepted_nonce":"0"}]}]}`, string(statusJSON))

	stake, ok := math.NewIntFromString("3000000000000000000000000")
	require.True(ok)

	reportsJSON, err := marshaler.Marshal(&types.QueryParticipationReportsResponse{
		ParticipationReports: []types.ParticipationReport{{
			Id:         1,
			RecordTime: recordTime,
			StartBlock: 25600,
			EndBlock:   25855,
			Milestones: 16,
			Validators: []types.Participation{
				{ValidatorId: 1, MilestonesVoted: 16, EthereumStake: stake, PolygonStake: math.ZeroInt(), InTransit: math.ZeroInt(), VotingPower: 3000000},
				{ValidatorId: 2},
			},
		}},
	})
	require.NoError(err)
	require.JSONEq(`{"participation_reports":[{"id":"1","record_time":"2026-11-18T00:30:00Z",
		"start_block":"25600","end_block":"25855","milestones":"16","validators":[
		{"validator_id":"1","milestones_voted":"16","ethereum_stake":"3000000000000000000000000",
		 "polygon_stake":"0","in_transit":"0","voting_power":"3000000"},
		{"validator_id":"2","milestones_voted":"0","ethereum_stake":"0",
		 "polygon_stake":"0","in_transit":"0","voting_power":"0"}]}]}`, string(reportsJSON))
}

// restGateway is the REST gateway a node serves, with its JSON options.
func restGateway() *gwruntime.ServeMux {
	return api.New(client.Context{}, log.NewNopLogger(), nil).GRPCGatewayRouter
}

func (s *KeeperTestSuite) TestQueryValidatorStake() {
	ctx, require, keeper := s.ctx, s.Require(), s.stakeKeeper
	queryServer := stakeKeeper.NewQueryServer(keeper)
	testutil.LoadRandomValidatorSet(require, 2, keeper, ctx, false, 0, 0)

	validator, err := keeper.GetValidatorFromValID(ctx, 1)
	require.NoError(err)

	res, err := queryServer.GetValidatorStake(ctx, &types.QueryValidatorStakeRequest{Id: 1})
	require.NoError(err)
	require.True(res.Stake.Equal(types.ValidatorStakeFromVotingPower(1, validator.VotingPower)), "derived from the voting power")

	stored := res.Stake
	stored.PolygonNonce, stored.PolygonStake = 4, math.NewInt(9)
	require.NoError(keeper.SetValidatorStake(ctx, stored))
	res, err = queryServer.GetValidatorStake(ctx, &types.QueryValidatorStakeRequest{Id: 1})
	require.NoError(err)
	require.Equal(uint64(4), res.Stake.PolygonNonce)

	res, err = queryServer.GetValidatorStake(ctx, &types.QueryValidatorStakeRequest{Id: 77})
	require.NoError(err)
	require.True(res.Stake.Equal(types.NewValidatorStake(77)), "an unknown validator has nothing staked")

	_, err = queryServer.GetValidatorStake(ctx, nil)
	require.Equal(codes.InvalidArgument, status.Code(err))
}
