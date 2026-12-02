package api

const (
	// Query API methods.

	GetCurrentValidatorSetMethod    = "GetCurrentValidatorSet"
	GetSignerByAddressMethod        = "GetSignerByAddress"
	GetValidatorByIdMethod          = "GetValidatorById"
	GetTotalPowerMethod             = "GetTotalPower"
	IsStakeTxOldMethod              = "IsStakeTxOld"
	GetCurrentProposerMethod        = "GetCurrentProposer"
	GetProposersByTimesMethod       = "GetProposersByTimes"
	GetValidatorStatusRecordsMethod = "GetValidatorStatusRecords"
	GetParticipationReportsMethod   = "GetParticipationReports"
	GetValidatorStakeMethod         = "GetValidatorStake"

	// Transaction API methods.

	ValidatorJoinMethod  = "ValidatorJoin"
	StakeUpdateMethod    = "StakeUpdate"
	SignerUpdateMethod   = "SignerUpdate"
	ValidatorExitMethod  = "ValidatorExit"
	PolygonStakingMethod = "PolygonStaking"
	StakeMigrationMethod = "StakeMigration"

	// Side message handler methods.

	SideHandleMsgValidatorJoinMethod  = "SideHandleMsgValidatorJoin"
	SideHandleMsgStakeUpdateMethod    = "SideHandleMsgStakeUpdate"
	SideHandleMsgSignerUpdateMethod   = "SideHandleMsgSignerUpdate"
	SideHandleMsgValidatorExitMethod  = "SideHandleMsgValidatorExit"
	SideHandlePolygonStakingMethod    = "SideHandlePolygonStaking"
	SideHandleMsgStakeMigrationMethod = "SideHandleMsgStakeMigration"

	// Post message handler methods.

	PostHandleMsgValidatorJoinMethod  = "PostHandleMsgValidatorJoin"
	PostHandleMsgStakeUpdateMethod    = "PostHandleMsgStakeUpdate"
	PostHandleMsgSignerUpdateMethod   = "PostHandleMsgSignerUpdate"
	PostHandleMsgValidatorExitMethod  = "PostHandleMsgValidatorExit"
	PostHandlePolygonStakingMethod    = "PostHandlePolygonStaking"
	PostHandleMsgStakeMigrationMethod = "PostHandleMsgStakeMigration"
)
