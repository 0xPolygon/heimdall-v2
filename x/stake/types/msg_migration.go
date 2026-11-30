package types

import (
	sdkmath "cosmossdk.io/math"
	hexCodec "github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"

	util "github.com/0xPolygon/heimdall-v2/common/hex"
)

var _ sdk.Msg = &MsgStakeMigration{}

// NewMsgStakeMigration creates a new MsgStakeMigration instance.
func NewMsgStakeMigration(
	from string, id uint64, newAmount, migratedAmount sdkmath.Int, validatorMigration bool,
	txHash []byte, logIndex, migrationLogIndex, blockNumber, nonce uint64,
) *MsgStakeMigration {
	return &MsgStakeMigration{
		From:               util.FormatAddress(from),
		ValId:              id,
		NewAmount:          newAmount,
		MigratedAmount:     migratedAmount,
		ValidatorMigration: validatorMigration,
		TxHash:             txHash,
		LogIndex:           logIndex,
		MigrationLogIndex:  migrationLogIndex,
		BlockNumber:        blockNumber,
		Nonce:              nonce,
	}
}

// ValidateBasic accepts a new amount of zero: a migration can take the last of a validator's
// Ethereum stake.
func (msg MsgStakeMigration) ValidateBasic() error {
	if msg.ValId == 0 {
		return ErrInvalidMsg.Wrapf(errInvalidValidatorID, msg.ValId)
	}

	addrBytes, err := hexCodec.NewHexCodec().StringToBytes(msg.From)
	if err != nil || sdk.AccAddress(addrBytes).Empty() {
		return ErrInvalidMsg.Wrapf(errInvalidProposer, msg.From)
	}

	if msg.NewAmount.IsNil() || msg.NewAmount.IsNegative() || msg.NewAmount.GT(MaxValidatorStake) {
		return ErrInvalidMsg.Wrap("new amount must be set, not negative and within the maximum stake")
	}
	if msg.MigratedAmount.IsNil() || !msg.MigratedAmount.IsPositive() || msg.MigratedAmount.GT(MaxValidatorStake) {
		return ErrInvalidMsg.Wrap("migrated amount must be positive and within the maximum stake")
	}

	if len(msg.TxHash) != common.HashLength {
		return ErrInvalidMsg.Wrapf(errInvalidTxHash, msg.TxHash)
	}
	if msg.LogIndex == msg.MigrationLogIndex {
		return ErrInvalidMsg.Wrap("the stake update and the migration event are two logs")
	}

	return nil
}
