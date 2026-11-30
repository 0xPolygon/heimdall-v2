package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParticipationPeriod(t *testing.T) {
	period := ParticipationPeriod{StartBlock: 100, EndBlock: 50}
	require.Zero(t, period.BlocksCovered(), "a period with no block yet covers nothing")

	period.EndBlock = 100
	require.Equal(t, uint64(1), period.BlocksCovered())
	period.EndBlock = 355
	require.Equal(t, uint64(256), period.BlocksCovered())

	period.AddVotes(map[uint64]struct{}{7: {}, 3: {}})
	period.AddVotes(map[uint64]struct{}{3: {}, 1_000_000: {}})
	period.AddVotes(nil)

	require.Equal(t, []ValidatorVotes{
		{ValId: 3, MilestonesVoted: 2},
		{ValId: 7, MilestonesVoted: 1},
		{ValId: 1_000_000, MilestonesVoted: 1},
	}, period.Votes)
	require.Equal(t, map[uint64]uint64{3: 2, 7: 1, 1_000_000: 1}, period.VotesByValidator())
}

func TestParamsValidate(t *testing.T) {
	require.NoError(t, DefaultParams().Validate())
	for field, zero := range map[string]func(*Params){
		"participation_report_blocks": func(p *Params) { p.ParticipationReportBlocks = 0 },
		"max_validators":              func(p *Params) { p.MaxValidators = 0 },
		"polygon_validator_id_start":  func(p *Params) { p.PolygonValidatorIdStart = 0 },
	} {
		params := DefaultParams()
		zero(&params)
		require.ErrorContains(t, params.Validate(), field+" must be positive")
	}
}

func TestGenesisState_ValidateRecords(t *testing.T) {
	statusRecords := func(ids ...uint64) GenesisState {
		var data GenesisState
		for _, id := range ids {
			data.ValidatorStatusRecords = append(data.ValidatorStatusRecords, ValidatorStatusRecord{Id: id})
		}
		return data
	}
	reports := func(ids ...uint64) GenesisState {
		var data GenesisState
		for _, id := range ids {
			data.ParticipationReports = append(data.ParticipationReports, ParticipationReport{Id: id})
		}
		return data
	}

	require.NoError(t, GenesisState{}.Validate())
	require.NoError(t, statusRecords(1, 2, 3).Validate())
	require.NoError(t, reports(1, 2).Validate())
	params := DefaultParams()
	require.NoError(t, GenesisState{NativeStakingParams: &params}.Validate())

	require.ErrorContains(t, statusRecords(0).Validate(), "validator status record 0 has ID 0")
	require.ErrorContains(t, statusRecords(2).Validate(), "validator status record 0 has ID 2")
	require.ErrorContains(t, statusRecords(1, 3).Validate(), "validator status record 1 has ID 3")
	require.ErrorContains(t, statusRecords(1, 1).Validate(), "validator status record 1 has ID 1")
	require.ErrorContains(t, reports(1, 2, 2).Validate(), "participation report 2 has ID 2")
	require.ErrorContains(t, GenesisState{NativeStakingParams: &Params{}}.Validate(), "participation_report_blocks")
}
