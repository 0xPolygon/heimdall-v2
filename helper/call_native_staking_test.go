package helper

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/eventshub"
)

func TestFindStakeMigrations(t *testing.T) {
	// Not parallel: sets the global EventsHub address.
	hub := common.HexToAddress("0x00000000000000000000000000000000000000bb")
	previous := GetEventsHubAddress()
	SetEventsHubAddress(hub.Hex())
	t.Cleanup(func() { SetEventsHubAddress(previous) })

	hubABI, err := eventshub.EventshubMetaData.GetAbi()
	require.NoError(t, err)
	caller := &countingDecoder{StakeMigrationDecoder: &ContractCaller{EventsHubABI: *hubABI}}

	migration := func(contractABI *abi.ABI, name string, address common.Address, valID, nonce, amount int64, index uint) *ethTypes.Log {
		event := contractABI.Events[name]
		data, err := event.Inputs.NonIndexed().Pack(big.NewInt(amount), big.NewInt(1))
		require.NoError(t, err)
		return &ethTypes.Log{
			Address: address,
			Topics:  []common.Hash{event.ID, common.BigToHash(big.NewInt(valID)), common.BigToHash(big.NewInt(nonce)), {}},
			Data:    data,
			Index:   index,
		}
	}

	receipt := &ethTypes.Receipt{Logs: []*ethTypes.Log{
		{Address: common.HexToAddress("0x01"), Index: 0},
		migration(hubABI, StakeMigratedEvent, common.HexToAddress("0x02"), 7, 3, 50, 1), // not EventsHub's
		migration(hubABI, StakeMigratedEvent, hub, 8, 3, 60, 2),                         // another validator
		migration(hubABI, StakeMigratedEvent, hub, 7, 4, 70, 3),                         // another stake update
		migration(hubABI, StakeMigratedEvent, hub, 7, 3, 80, 4),
		migration(hubABI, ValidatorMigratedEvent, hub, 7, 3, 90, 5),
		{Address: hub, Topics: []common.Hash{common.HexToHash("0x01")}, Index: 6}, // another EventsHub event
	}}

	require.Equal(t, []StakeMigration{
		{LogIndex: 4, Amount: big.NewInt(80)},
		{LogIndex: 5, Amount: big.NewInt(90), Validator: true},
	}, FindStakeMigrations(caller, receipt, 7, 3))
	require.Equal(t, 5, caller.decoded, "only EventsHub's logs are decoded")
	require.Equal(t, []StakeMigration{{LogIndex: 2, Amount: big.NewInt(60)}}, FindStakeMigrations(caller, receipt, 8, 3))
	require.Empty(t, FindStakeMigrations(caller, receipt, 9, 3))
	require.Empty(t, FindStakeMigrations(caller, &ethTypes.Receipt{}, 7, 3))
}

func TestIsEventOf(t *testing.T) {
	t.Parallel()

	tooLarge := new(big.Int).Lsh(big.NewInt(1), 64)
	sameLowBits := new(big.Int).Add(tooLarge, big.NewInt(7))

	require.True(t, IsEventOf(7, 3, big.NewInt(7), big.NewInt(3)))
	require.False(t, IsEventOf(7, 3, big.NewInt(8), big.NewInt(3)))
	require.False(t, IsEventOf(7, 3, big.NewInt(7), big.NewInt(4)))
	// a value beyond 64 bits is not the one its low bits spell
	require.False(t, IsEventOf(7, 3, sameLowBits, big.NewInt(3)))
	require.False(t, IsEventOf(3, 7, big.NewInt(3), sameLowBits))
}

// countingDecoder counts the logs it is asked to decode as a StakeMigrated event.
type countingDecoder struct {
	StakeMigrationDecoder
	decoded int
}

func (d *countingDecoder) DecodeStakeMigratedEvent(address string, receipt *ethTypes.Receipt, logIndex uint64) (*eventshub.EventshubStakeMigrated, error) {
	d.decoded++
	return d.StakeMigrationDecoder.DecodeStakeMigratedEvent(address, receipt, logIndex)
}
