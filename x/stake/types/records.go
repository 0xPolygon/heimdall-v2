package types

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// DefaultParticipationReportBlocks matches the 256 Bor blocks between two stake update calls.
const DefaultParticipationReportBlocks = 256

// DefaultMaxValidators is the size of the validator set that Ethereum's StakeManager enforced
// while it took registrations.
const DefaultMaxValidators = 105

// DefaultPolygonValidatorIDStart is the first validator ID the Polygon staking contract hands out.
const DefaultPolygonValidatorIDStart = 1_000_000

// DefaultParams returns the default parameters of Polygon-native staking.
func DefaultParams() Params {
	return Params{
		ParticipationReportBlocks: DefaultParticipationReportBlocks,
		MaxValidators:             DefaultMaxValidators,
		PolygonValidatorIdStart:   DefaultPolygonValidatorIDStart,
	}
}

// Validate checks the parameters of Polygon-native staking.
func (p Params) Validate() error {
	if p.ParticipationReportBlocks == 0 {
		return errors.New("participation_report_blocks must be positive")
	}
	if p.MaxValidators == 0 {
		return errors.New("max_validators must be positive")
	}
	if p.PolygonValidatorIdStart == 0 {
		return errors.New("polygon_validator_id_start must be positive")
	}

	return nil
}

// BlocksCovered returns the number of Bor blocks the period's milestones cover.
func (p ParticipationPeriod) BlocksCovered() uint64 {
	if p.EndBlock < p.StartBlock {
		return 0
	}

	return p.EndBlock - p.StartBlock + 1
}

// VotesByValidator returns the milestones each validator voted for in the period.
func (p ParticipationPeriod) VotesByValidator() map[uint64]uint64 {
	votes := make(map[uint64]uint64, len(p.Votes))
	for _, v := range p.Votes {
		votes[v.ValId] = v.MilestonesVoted
	}

	return votes
}

// AddVotes counts one more milestone for each supporter, keeping the votes in validator ID order.
func (p *ParticipationPeriod) AddVotes(supporters map[uint64]struct{}) {
	votes := p.VotesByValidator()
	for id := range supporters {
		votes[id]++
	}

	p.Votes = make([]ValidatorVotes, 0, len(votes))
	for _, id := range slices.Sorted(maps.Keys(votes)) {
		p.Votes = append(p.Votes, ValidatorVotes{ValId: id, MilestonesVoted: votes[id]})
	}
}

// validateRecordIDs checks that a record list's IDs start at 1 and go up by one.
func validateRecordIDs[R any](list string, records []R, id func(R) uint64) error {
	for i, record := range records {
		if id(record) != uint64(i)+1 {
			return fmt.Errorf("%s %d has ID %d: IDs must start at 1 and have no gaps", list, i, id(record))
		}
	}

	return nil
}

// validateRecords checks the record lists, the open participation period and the parameters of
// Polygon-native staking in a genesis state.
func (data GenesisState) validateRecords() error {
	if err := validateRecordIDs("validator status record", data.ValidatorStatusRecords, func(r ValidatorStatusRecord) uint64 { return r.Id }); err != nil {
		return err
	}

	if err := validateRecordIDs("participation report", data.ParticipationReports, func(r ParticipationReport) uint64 { return r.Id }); err != nil {
		return err
	}

	if data.NativeStakingParams != nil {
		return data.NativeStakingParams.Validate()
	}

	return nil
}
