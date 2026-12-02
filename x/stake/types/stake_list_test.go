package types

import (
	"encoding/hex"
	"math/big"
	"testing"

	"cosmossdk.io/math"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// The list's bytes are what Ethereum hashes and decodes, so they must be exactly
// abi.encode(StakeListEntry[]).
func TestStakeListEncode(t *testing.T) {
	// polygon-staking-prototype's EMPTY_LIST_HASH: keccak256(abi.encode(uint256(32), uint256(0)))
	emptyEncoding := append(common.LeftPadBytes([]byte{32}, 32), make([]byte, 32)...)
	require.Equal(t, emptyEncoding, StakeList{}.Encode())
	require.Equal(t, crypto.Keccak256(emptyEncoding), StakeList{}.Hash())

	signer := common.HexToAddress("0x00000000000000000000000000000000000000Aa")
	stake, _ := math.NewIntFromString("500000000000000000000000")
	list := StakeList{
		FromHeight: 77,
		Entries: []StakeListEntry{
			{ValidatorId: 3, Stake: stake, Migrated: math.NewInt(250), Signer: ""},
			{ValidatorId: 1_000_000, Stake: math.ZeroInt(), Migrated: math.ZeroInt(), Signer: signer.Hex()},
		},
		Nonces: []ReflectedNonce{{ValId: 3, Nonce: 9}},
	}

	entryType, err := abi.NewType("tuple[]", "", []abi.ArgumentMarshaling{
		{Name: "validatorId", Type: "uint256"},
		{Name: "stake", Type: "uint256"},
		{Name: "migrated", Type: "uint256"},
		{Name: "signer", Type: "address"},
	})
	require.NoError(t, err)
	type entry struct {
		ValidatorId *big.Int
		Stake       *big.Int
		Migrated    *big.Int
		Signer      common.Address
	}
	want, err := abi.Arguments{{Type: entryType}}.Pack([]entry{
		{big.NewInt(3), stake.BigInt(), big.NewInt(250), common.Address{}},
		{big.NewInt(1_000_000), big.NewInt(0), big.NewInt(0), signer},
	})
	require.NoError(t, err)

	require.Equal(t, hex.EncodeToString(want), hex.EncodeToString(list.Encode()))
	require.Len(t, list.Encode(), 64+128*2)
	require.Equal(t, crypto.Keccak256(want), list.Hash())

	// neither the height nor the reflected nonces are part of what Ethereum sees
	other := list
	other.FromHeight, other.Nonces = 78, nil
	require.Equal(t, list.Hash(), other.Hash())
}

func TestStakeListLookups(t *testing.T) {
	list := StakeList{
		FromHeight: 10,
		Entries:    []StakeListEntry{{ValidatorId: 7, Stake: math.NewInt(5), Migrated: math.ZeroInt()}},
		Nonces:     []ReflectedNonce{{ValId: 2, Nonce: 4}, {ValId: 7, Nonce: 1}},
	}

	entry, named := list.Entry(7)
	require.True(t, named)
	require.Equal(t, uint64(7), entry.ValidatorId)
	_, named = list.Entry(2)
	require.False(t, named)

	require.Equal(t, uint64(4), list.ReflectedNonce(2))
	require.Zero(t, list.ReflectedNonce(3))
	require.Equal(t, []uint64{2, 7}, list.ValidatorIDs())

	later := list
	later.FromHeight = 11
	require.True(t, list.SameAs(later), "the same list holding from another height")
	later.Nonces = later.Nonces[:1]
	require.False(t, list.SameAs(later))
	later = list
	later.Entries = nil
	require.False(t, list.SameAs(later))
}
