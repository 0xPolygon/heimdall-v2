package types

// stake module event types
var (
	EventTypeValidatorJoin  = "validator-join"
	EventTypeSignerUpdate   = "signer-update"
	EventTypeStakeUpdate    = "stake-update"
	EventTypeValidatorExit  = "validator-exit"
	EventTypePolygonStaking = "polygon-staking"

	AttributeKeySigner         = "signer"
	AttributeKeyValidatorID    = "validator-id"
	AttributeKeyValidatorNonce = "validator-nonce"

	AttributeValueCategory = ModuleName
)
