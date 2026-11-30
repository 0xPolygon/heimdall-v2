package types

import (
	"testing"

	"cosmossdk.io/math"
	"github.com/stretchr/testify/require"
)

func pol(tenths int64) math.Int {
	return math.NewInt(tenths).Mul(math.NewIntWithDecimal(1, 17))
}

func TestValidatorStakeVotingPower(t *testing.T) {
	tests := []struct {
		name                                string
		ethereum, polygon, migrated, landed int64 // tenths of a POL
		inTransit                           int64
		power                               int64
	}{
		{name: "nothing staked"},
		{name: "ethereum only", ethereum: 25, power: 2},
		{name: "fractions on both chains add up before truncating", ethereum: 16, polygon: 6, power: 2},
		{name: "migrating POL counts while in transit", ethereum: 10, migrated: 30, inTransit: 30, power: 4},
		{name: "landed POL is counted once", ethereum: 10, polygon: 30, migrated: 30, landed: 30, power: 4},
		{name: "partly landed", ethereum: 10, polygon: 20, migrated: 30, landed: 20, inTransit: 10, power: 4},
		{name: "below one POL has no power", ethereum: 4, polygon: 5},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stake := ValidatorStake{
				ValId:         1,
				EthereumStake: pol(tc.ethereum),
				PolygonStake:  pol(tc.polygon),
				Migrated:      pol(tc.migrated),
				Landed:        pol(tc.landed),
			}

			require.NoError(t, stake.Validate())
			require.Equal(t, pol(tc.inTransit).String(), stake.InTransit().String())
			require.Equal(t, tc.power, stake.VotingPower())
		})
	}
}

func TestValidatorStakeFromVotingPower(t *testing.T) {
	stake := ValidatorStakeFromVotingPower(7, 1500)

	expected := NewValidatorStake(7)
	expected.EthereumStake = pol(15000)
	require.True(t, expected.Equal(stake))
	require.Equal(t, int64(1500), stake.VotingPower())
	empty := NewValidatorStake(7)
	require.True(t, empty.Equal(ValidatorStakeFromVotingPower(7, 0)))
	require.False(t, empty.Equal(stake))
}

func TestValidatorStakeValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ValidatorStake)
		err    string
	}{
		{name: "empty record", mutate: func(*ValidatorStake) {}},
		{name: "total at the maximum", mutate: func(s *ValidatorStake) { s.PolygonStake = MaxValidatorStake }},
		{name: "landed equal to migrated", mutate: func(s *ValidatorStake) { s.Migrated, s.Landed = pol(10), pol(10) }},
		{name: "unset amount", mutate: func(s *ValidatorStake) { s.Landed = math.Int{} }, err: "unset or negative"},
		{name: "negative ethereum stake", mutate: func(s *ValidatorStake) { s.EthereumStake = math.NewInt(-1) }, err: "unset or negative"},
		{name: "negative polygon stake", mutate: func(s *ValidatorStake) { s.PolygonStake = math.NewInt(-1) }, err: "unset or negative"},
		{name: "negative migrated", mutate: func(s *ValidatorStake) { s.Migrated = math.NewInt(-1) }, err: "unset or negative"},
		{name: "more landed than migrated", mutate: func(s *ValidatorStake) { s.Migrated, s.Landed = pol(10), pol(11) }, err: "landed"},
		{name: "total above the maximum", mutate: func(s *ValidatorStake) {
			s.EthereumStake, s.Migrated = MaxValidatorStake, math.OneInt()
		}, err: "above the maximum"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stake := NewValidatorStake(3)
			tc.mutate(&stake)

			err := stake.Validate()
			if tc.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestGenesisState_ValidateValidatorStakes(t *testing.T) {
	valid := ValidatorStakeFromVotingPower(1, 10)

	require.NoError(t, GenesisState{ValidatorStakes: []ValidatorStake{valid, NewValidatorStake(2)}}.Validate())
	require.ErrorContains(t, GenesisState{ValidatorStakes: []ValidatorStake{valid, valid}}.Validate(), "duplicate stake record")
	require.ErrorContains(t, GenesisState{ValidatorStakes: []ValidatorStake{{ValId: 1}}}.Validate(), "unset or negative")
}

func TestValidatorStakeRegistration(t *testing.T) {
	stake := NewValidatorStake(1)
	require.False(t, stake.OnPolygon())
	require.False(t, stake.Exiting())

	for _, registration := range []Registration{Registration_REGISTRATION_POLYGON, Registration_REGISTRATION_MIGRATED} {
		stake.Registration = registration
		require.True(t, stake.OnPolygon())
	}

	stake.PendingExitNonce = 4
	require.True(t, stake.Exiting(), "an exit that is held")
	stake.PendingExitNonce, stake.Exited = 0, true
	require.True(t, stake.Exiting(), "an exit in effect")
}
