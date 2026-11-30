package types

import (
	"fmt"

	"cosmossdk.io/math"
)

var (
	weiPerPOL = math.NewIntWithDecimal(1, 18)

	// MaxValidatorStake bounds the POL counted for one validator, in wei: 100 billion POL, about
	// ten times the supply. A total above it is refused before it can reach the validator set,
	// whose update fails the block when the voting powers overflow.
	MaxValidatorStake = math.NewIntWithDecimal(1, 29)
)

// NewValidatorStake returns a validator's stake record with nothing staked.
func NewValidatorStake(valID uint64) ValidatorStake {
	return ValidatorStake{
		ValId:         valID,
		EthereumStake: math.ZeroInt(),
		PolygonStake:  math.ZeroInt(),
		Migrated:      math.ZeroInt(),
		Landed:        math.ZeroInt(),
	}
}

// ValidatorStakeFromVotingPower returns the record of a validator whose stake has all been on
// Ethereum: its voting power is that stake in whole POL.
func ValidatorStakeFromVotingPower(valID uint64, votingPower int64) ValidatorStake {
	stake := NewValidatorStake(valID)
	stake.EthereumStake = math.NewInt(votingPower).Mul(weiPerPOL)

	return stake
}

// OnPolygon reports whether the validator's key changes and exits happen on Polygon.
func (s ValidatorStake) OnPolygon() bool {
	return s.Registration != Registration_REGISTRATION_ETHEREUM
}

// Exiting reports whether the validator has exited on Polygon, in effect or not yet.
func (s ValidatorStake) Exiting() bool {
	return s.Exited || s.PendingExitNonce != 0
}

// InTransit returns the POL migrating to Polygon that has not landed.
func (s ValidatorStake) InTransit() math.Int {
	return s.Migrated.Sub(s.Landed)
}

// Total returns all the POL counted for the validator, in wei.
func (s ValidatorStake) Total() math.Int {
	return s.EthereumStake.Add(s.PolygonStake).Add(s.InTransit())
}

// VotingPower returns the whole POL in the validator's total stake. The sum is taken in wei and
// truncated once, so fractions of a POL on the two chains add up.
func (s ValidatorStake) VotingPower() int64 {
	return s.Total().Quo(weiPerPOL).Int64()
}

// Validate checks that the record can be stored: every amount is set and not negative, no more
// has landed than migrated, and the total is within MaxValidatorStake, so VotingPower fits.
func (s ValidatorStake) Validate() error {
	for _, amount := range []math.Int{s.EthereumStake, s.PolygonStake, s.Migrated, s.Landed} {
		if amount.IsNil() || amount.IsNegative() {
			return fmt.Errorf("validator %d has an unset or negative stake amount", s.ValId)
		}
	}

	if s.Landed.GT(s.Migrated) {
		return fmt.Errorf("validator %d has more POL landed (%s) than migrated (%s)", s.ValId, s.Landed, s.Migrated)
	}

	if s.Total().GT(MaxValidatorStake) {
		return fmt.Errorf("validator %d has %s wei staked, above the maximum", s.ValId, s.Total())
	}

	return nil
}
