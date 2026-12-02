package types

import (
	"maps"
	"math/big"
	"slices"

	"cosmossdk.io/math"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Encode returns the entries as Ethereum takes them in a checkpoint's calldata:
// abi.encode(StakeListEntry[]), where an entry is (uint256 validatorId, uint256 stake,
// uint256 migrated, address signer). That is 64 bytes and 128 more per entry.
func (l StakeList) Encode() []byte {
	out := make([]byte, 0, 64+128*len(l.Entries))
	out = append(out, word(big.NewInt(32))...)
	out = append(out, word(big.NewInt(int64(len(l.Entries))))...)

	for _, entry := range l.Entries {
		out = append(out, word(new(big.Int).SetUint64(entry.ValidatorId))...)
		out = append(out, word(entry.Stake.BigInt())...)
		out = append(out, word(entry.Migrated.BigInt())...)
		out = append(out, common.LeftPadBytes(common.HexToAddress(entry.Signer).Bytes(), 32)...)
	}

	return out
}

// Hash returns the hash a checkpoint carries for the list: keccak256 of the encoded entries,
// which Ethereum compares with the hash of the bytes it is given with the next checkpoint.
func (l StakeList) Hash() []byte {
	return crypto.Keccak256(l.Encode())
}

// Entry returns the list's entry for the validator, and whether the list names it.
func (l StakeList) Entry(valID uint64) (StakeListEntry, bool) {
	for _, entry := range l.Entries {
		if entry.ValidatorId == valID {
			return entry, true
		}
	}

	return StakeListEntry{}, false
}

// ReflectedNonce returns the Polygon nonce of the validator's latest staking event that the
// list reflects, or 0.
func (l StakeList) ReflectedNonce(valID uint64) uint64 {
	for _, reflected := range l.Nonces {
		if reflected.ValId == valID {
			return reflected.Nonce
		}
	}

	return 0
}

// ValidatorIDs returns, in ascending order, every validator the list names or reflects an event
// of.
func (l StakeList) ValidatorIDs() []uint64 {
	ids := make(map[uint64]struct{})
	for _, entry := range l.Entries {
		ids[entry.ValidatorId] = struct{}{}
	}
	for _, reflected := range l.Nonces {
		ids[reflected.ValId] = struct{}{}
	}

	return slices.Sorted(maps.Keys(ids))
}

// SameAs reports whether two lists have the same entries and reflected nonces, whatever height
// they hold from.
func (l StakeList) SameAs(other StakeList) bool {
	l.FromHeight = other.FromHeight
	return l.Equal(other)
}

func word(value *big.Int) []byte {
	return common.LeftPadBytes(value.Bytes(), 32)
}

// SignerWeight is the stake Ethereum counts for the validator behind a signer when it checks a
// checkpoint's signatures, in wei.
type SignerWeight struct {
	Signer string
	Weight math.Int
}
