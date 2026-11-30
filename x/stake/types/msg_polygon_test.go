package types

import (
	"testing"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func TestPolygonStakingMsgsValidateBasic(t *testing.T) {
	from := common.HexToAddress("0x00000000000000000000000000000000000000f1").Hex()
	pubKey := secp256k1.GenPrivKey().PubKey().Bytes()
	txHash := common.Hash{1}.Bytes()
	one := math.OneInt()

	builders := map[string]func(from string, id uint64, txHash []byte, nonce uint64) PolygonStakingMsg{
		"register": func(from string, id uint64, txHash []byte, nonce uint64) PolygonStakingMsg {
			return NewMsgPolygonValidatorRegister(from, id, pubKey, txHash, 2, 30, nonce)
		},
		"stake update": func(from string, id uint64, txHash []byte, nonce uint64) PolygonStakingMsg {
			return NewMsgPolygonStakeUpdate(from, id, one, math.ZeroInt(), txHash, 2, 30, nonce)
		},
		"signer update": func(from string, id uint64, txHash []byte, nonce uint64) PolygonStakingMsg {
			return NewMsgPolygonSignerUpdate(from, id, pubKey, txHash, 2, 30, nonce)
		},
		"exit": func(from string, id uint64, txHash []byte, nonce uint64) PolygonStakingMsg {
			return NewMsgPolygonValidatorExit(from, id, txHash, 2, 30, nonce)
		},
	}

	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			msg := build(from, 1_000_000, txHash, 1)
			require.NoError(t, msg.ValidateBasic())
			require.Equal(t, []uint64{1_000_000, 1, 2, 30}, []uint64{msg.GetValId(), msg.GetNonce(), msg.GetLogIndex(), msg.GetBlockNumber()})
			require.Equal(t, txHash, msg.GetTxHash())

			require.Error(t, build(from, 0, txHash, 1).ValidateBasic(), "validator ID zero")
			require.Error(t, build(from, 1_000_000, txHash, 0).ValidateBasic(), "nonce zero")
			require.Error(t, build(from, 1_000_000, txHash[:31], 1).ValidateBasic(), "short tx hash")
			require.Error(t, build("relayer", 1_000_000, txHash, 1).ValidateBasic(), "sender not hex")
			require.Error(t, build("", 1_000_000, txHash, 1).ValidateBasic(), "sender empty")
		})
	}

	for name, key := range map[string][]byte{
		"missing":         nil,
		"compressed":      pubKey[:33],
		"without prefix":  pubKey[1:],
		"wrong prefix":    append([]byte{0x02}, pubKey[1:]...),
		"one byte longer": append(append([]byte{}, pubKey...), 0),
	} {
		require.Error(t, NewMsgPolygonValidatorRegister(from, 1_000_000, key, txHash, 2, 30, 1).ValidateBasic(), name)
		require.Error(t, NewMsgPolygonSignerUpdate(from, 1_000_000, key, txHash, 2, 30, 1).ValidateBasic(), name)
	}

	for name, amounts := range map[string][2]math.Int{
		"stake unset":        {{}, one},
		"landed unset":       {one, {}},
		"stake negative":     {math.NewInt(-1), one},
		"landed negative":    {one, math.NewInt(-1)},
		"stake above limit":  {MaxValidatorStake.AddRaw(1), one},
		"landed above limit": {one, MaxValidatorStake.AddRaw(1)},
	} {
		require.Error(t, NewMsgPolygonStakeUpdate(from, 1_000_000, amounts[0], amounts[1], txHash, 2, 30, 1).ValidateBasic(), name)
	}
	require.NoError(t, NewMsgPolygonStakeUpdate(from, 1_000_000, MaxValidatorStake, MaxValidatorStake, txHash, 2, 30, 1).ValidateBasic())

	// the messages that relay Ethereum events have the same getters and are not Polygon messages
	for _, msg := range []sdk.Msg{&MsgValidatorJoin{}, &MsgStakeUpdate{}, &MsgSignerUpdate{}, &MsgValidatorExit{}} {
		_, ok := msg.(PolygonStakingMsg)
		require.False(t, ok)
	}

	require.Equal(t, "30_2", PolygonSequence(30, 2))
	key := secp256k1.PubKey{Key: pubKey}
	require.Equal(t, key.Address().Bytes(), common.HexToAddress(SignerAddress(pubKey)).Bytes())
}
