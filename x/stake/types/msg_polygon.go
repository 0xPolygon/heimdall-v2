package types

import (
	"fmt"

	sdkmath "cosmossdk.io/math"
	hexCodec "github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"

	util "github.com/0xPolygon/heimdall-v2/common/hex"
)

var (
	_ PolygonStakingMsg = &MsgPolygonValidatorRegister{}
	_ PolygonStakingMsg = &MsgPolygonStakeUpdate{}
	_ PolygonStakingMsg = &MsgPolygonSignerUpdate{}
	_ PolygonStakingMsg = &MsgPolygonValidatorExit{}
)

// PolygonStakingMsg relays one event of the Polygon staking contract. The event is identified
// by its Bor block and log index, and ordered by the validator's Polygon nonce.
type PolygonStakingMsg interface {
	sdk.Msg
	sdk.HasValidateBasic
	GetValId() uint64
	GetNonce() uint64
	GetTxHash() []byte
	GetLogIndex() uint64
	GetBlockNumber() uint64

	// polygonStakingMsg marks the four messages. The messages that relay Ethereum staking
	// events have every other method above, and must not be taken for these.
	polygonStakingMsg()
}

func (*MsgPolygonValidatorRegister) polygonStakingMsg() {}
func (*MsgPolygonStakeUpdate) polygonStakingMsg()       {}
func (*MsgPolygonSignerUpdate) polygonStakingMsg()      {}
func (*MsgPolygonValidatorExit) polygonStakingMsg()     {}

// PolygonSequence identifies a Polygon staking event. Heimdall keeps the sequences it has
// processed apart from those of Ethereum events, whose block numbers overlap.
func PolygonSequence(blockNumber, logIndex uint64) string {
	return fmt.Sprintf("%d_%d", blockNumber, logIndex)
}

// SignerAddress returns the address of an uncompressed secp256k1 public key.
func SignerAddress(pubKey []byte) string {
	key := secp256k1.PubKey{Key: pubKey}

	return util.FormatAddress(key.Address().String())
}

func NewMsgPolygonValidatorRegister(from string, id uint64, pubKey, txHash []byte, logIndex, blockNumber, nonce uint64) *MsgPolygonValidatorRegister {
	return &MsgPolygonValidatorRegister{
		From:         util.FormatAddress(from),
		ValId:        id,
		SignerPubKey: pubKey,
		TxHash:       txHash,
		LogIndex:     logIndex,
		BlockNumber:  blockNumber,
		Nonce:        nonce,
	}
}

func (msg MsgPolygonValidatorRegister) ValidateBasic() error {
	if err := validateSignerPubKey(msg.SignerPubKey); err != nil {
		return err
	}

	return validatePolygonStakingMsg(msg.From, msg.ValId, msg.Nonce, msg.TxHash)
}

func NewMsgPolygonStakeUpdate(from string, id uint64, stake, landed sdkmath.Int, txHash []byte, logIndex, blockNumber, nonce uint64) *MsgPolygonStakeUpdate {
	return &MsgPolygonStakeUpdate{
		From:        util.FormatAddress(from),
		ValId:       id,
		Stake:       stake,
		Landed:      landed,
		TxHash:      txHash,
		LogIndex:    logIndex,
		BlockNumber: blockNumber,
		Nonce:       nonce,
	}
}

// ValidateBasic accepts a stake of zero: a validator's Polygon pool can empty.
func (msg MsgPolygonStakeUpdate) ValidateBasic() error {
	for _, amount := range []sdkmath.Int{msg.Stake, msg.Landed} {
		if amount.IsNil() || amount.IsNegative() || amount.GT(MaxValidatorStake) {
			return ErrInvalidMsg.Wrap("stake and landed must be set, not negative and within the maximum stake")
		}
	}

	return validatePolygonStakingMsg(msg.From, msg.ValId, msg.Nonce, msg.TxHash)
}

func NewMsgPolygonSignerUpdate(from string, id uint64, pubKey, txHash []byte, logIndex, blockNumber, nonce uint64) *MsgPolygonSignerUpdate {
	return &MsgPolygonSignerUpdate{
		From:            util.FormatAddress(from),
		ValId:           id,
		NewSignerPubKey: pubKey,
		TxHash:          txHash,
		LogIndex:        logIndex,
		BlockNumber:     blockNumber,
		Nonce:           nonce,
	}
}

func (msg MsgPolygonSignerUpdate) ValidateBasic() error {
	if err := validateSignerPubKey(msg.NewSignerPubKey); err != nil {
		return err
	}

	return validatePolygonStakingMsg(msg.From, msg.ValId, msg.Nonce, msg.TxHash)
}

func NewMsgPolygonValidatorExit(from string, id uint64, txHash []byte, logIndex, blockNumber, nonce uint64) *MsgPolygonValidatorExit {
	return &MsgPolygonValidatorExit{
		From:        util.FormatAddress(from),
		ValId:       id,
		TxHash:      txHash,
		LogIndex:    logIndex,
		BlockNumber: blockNumber,
		Nonce:       nonce,
	}
}

func (msg MsgPolygonValidatorExit) ValidateBasic() error {
	return validatePolygonStakingMsg(msg.From, msg.ValId, msg.Nonce, msg.TxHash)
}

func validatePolygonStakingMsg(from string, valID, nonce uint64, txHash []byte) error {
	if valID == 0 {
		return ErrInvalidMsg.Wrapf(errInvalidValidatorID, valID)
	}

	addrBytes, err := hexCodec.NewHexCodec().StringToBytes(from)
	if err != nil || sdk.AccAddress(addrBytes).Empty() {
		return ErrInvalidMsg.Wrapf(errInvalidProposer, from)
	}

	// the Polygon nonce starts at 1
	if nonce == 0 {
		return ErrInvalidMsg.Wrap("polygon nonce can't be zero")
	}

	if len(txHash) != common.HashLength {
		return ErrInvalidMsg.Wrapf(errInvalidTxHash, txHash)
	}

	return nil
}

// validateSignerPubKey requires an uncompressed secp256k1 public key: 0x04 and 64 bytes.
func validateSignerPubKey(pubKey []byte) error {
	if len(pubKey) != secp256k1.PubKeySize || pubKey[0] != 0x04 {
		return ErrInvalidMsg.Wrap("signer public key must be an uncompressed secp256k1 key")
	}

	return nil
}
