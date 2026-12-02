package helper

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/contracts/eventshub"
	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
)

// DecodePolygonValidatorRegisteredEvent decodes a validator registering on Polygon.
func (c *ContractCaller) DecodePolygonValidatorRegisteredEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*polygonstaking.PolygonstakingValidatorRegistered, error) {
	return decodeLog[polygonstaking.PolygonstakingValidatorRegistered](&c.PolygonStakingABI, ValidatorRegisteredEvent, contractAddressString, receipt, logIndex)
}

// DecodePolygonSignerUpdatedEvent decodes a Polygon-registered validator changing its signer key.
func (c *ContractCaller) DecodePolygonSignerUpdatedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*polygonstaking.PolygonstakingSignerUpdated, error) {
	return decodeLog[polygonstaking.PolygonstakingSignerUpdated](&c.PolygonStakingABI, SignerUpdatedEvent, contractAddressString, receipt, logIndex)
}

// DecodePolygonValidatorExitedEvent decodes a Polygon-registered validator exiting.
func (c *ContractCaller) DecodePolygonValidatorExitedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*polygonstaking.PolygonstakingValidatorExited, error) {
	return decodeLog[polygonstaking.PolygonstakingValidatorExited](&c.PolygonStakingABI, ValidatorExitedEvent, contractAddressString, receipt, logIndex)
}

// DecodePolygonStakeUpdateEvent decodes a validator's Polygon stake total and its landed migrations.
func (c *ContractCaller) DecodePolygonStakeUpdateEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*polygonstaking.PolygonstakingStakeUpdate, error) {
	return decodeLog[polygonstaking.PolygonstakingStakeUpdate](&c.PolygonStakingABI, StakeUpdateEvent, contractAddressString, receipt, logIndex)
}

// DecodeStakeMigratedEvent decodes a delegator's stake leaving Ethereum for Polygon.
func (c *ContractCaller) DecodeStakeMigratedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*eventshub.EventshubStakeMigrated, error) {
	return decodeLog[eventshub.EventshubStakeMigrated](&c.EventsHubABI, StakeMigratedEvent, contractAddressString, receipt, logIndex)
}

// DecodeValidatorMigratedEvent decodes a validator's self-stake leaving Ethereum for Polygon.
func (c *ContractCaller) DecodeValidatorMigratedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*eventshub.EventshubValidatorMigrated, error) {
	return decodeLog[eventshub.EventshubValidatorMigrated](&c.EventsHubABI, ValidatorMigratedEvent, contractAddressString, receipt, logIndex)
}

// StakeMigration is a StakeMigrated or ValidatorMigrated event that EventsHub logged for a
// validator's stake update.
type StakeMigration struct {
	LogIndex uint64
	Amount   *big.Int
	// Validator is set for a validator's self-stake, and unset for a delegator's stake.
	Validator bool
}

// StakeMigrationDecoder decodes EventsHub's two migration events.
type StakeMigrationDecoder interface {
	DecodeStakeMigratedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*eventshub.EventshubStakeMigrated, error)
	DecodeValidatorMigratedEvent(contractAddressString string, receipt *ethTypes.Receipt, logIndex uint64) (*eventshub.EventshubValidatorMigrated, error)
}

// FindStakeMigrations returns the migration events in the receipt that belong to the validator's
// stake update with the given Ethereum nonce. A stake update with one beside it is a migration,
// and one without is not.
func FindStakeMigrations(decoder StakeMigrationDecoder, receipt *ethTypes.Receipt, valID, nonce uint64) []StakeMigration {
	hub := GetEventsHubAddress()

	var found []StakeMigration
	for _, log := range receipt.Logs {
		// Most logs of a staking transaction are not EventsHub's. The decoders would refuse them
		// too, after searching the receipt for each.
		if log.Address != common.HexToAddress(hub) {
			continue
		}

		index := uint64(log.Index)
		if event, err := decoder.DecodeStakeMigratedEvent(hub, receipt, index); err == nil && IsEventOf(valID, nonce, event.ValidatorId, event.Nonce) {
			found = append(found, StakeMigration{LogIndex: index, Amount: event.Amount})
		}
		if event, err := decoder.DecodeValidatorMigratedEvent(hub, receipt, index); err == nil && IsEventOf(valID, nonce, event.ValidatorId, event.Nonce) {
			found = append(found, StakeMigration{LogIndex: index, Amount: event.Amount, Validator: true})
		}
	}

	return found
}

// IsEventOf reports whether an event's validator ID and nonce are the given ones.
func IsEventOf(valID, nonce uint64, eventValID, eventNonce *big.Int) bool {
	return eventValID.IsUint64() && eventValID.Uint64() == valID && eventNonce.IsUint64() && eventNonce.Uint64() == nonce
}
