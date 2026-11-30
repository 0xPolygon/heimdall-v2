package helper

import (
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
