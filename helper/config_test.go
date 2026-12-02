package helper

import (
	"fmt"
	"testing"
	"time"

	logger "cosmossdk.io/log"
	cfg "github.com/cometbft/cometbft/config"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestIsFeeWithdrawValidatorGate(t *testing.T) {
	prev := GetFeeWithdrawValidatorGateHeight()
	defer SetFeeWithdrawValidatorGateHeight(prev)

	t.Run("disabled when height is zero", func(t *testing.T) {
		SetFeeWithdrawValidatorGateHeight(0)
		require.False(t, IsFeeWithdrawValidatorGate(0))
		require.False(t, IsFeeWithdrawValidatorGate(1))
		require.False(t, IsFeeWithdrawValidatorGate(1_000_000))
	})

	t.Run("inactive strictly before activation height", func(t *testing.T) {
		SetFeeWithdrawValidatorGateHeight(100)
		require.False(t, IsFeeWithdrawValidatorGate(99))
	})

	t.Run("active at activation height", func(t *testing.T) {
		SetFeeWithdrawValidatorGateHeight(100)
		require.True(t, IsFeeWithdrawValidatorGate(100))
	})

	t.Run("active strictly after activation height", func(t *testing.T) {
		SetFeeWithdrawValidatorGateHeight(100)
		require.True(t, IsFeeWithdrawValidatorGate(101))
		require.True(t, IsFeeWithdrawValidatorGate(1_000_000))
	})
}

func TestIsZurichHardfork(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: hardfork height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: hardfork height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetZurichHardforkHeight()
	t.Cleanup(func() {
		SetZurichHardforkHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetZurichHardforkHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsZurichHardfork(tc.queryHeight))
		})
	}
}

func TestIsKyoto(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetKyotoHeight()
	t.Cleanup(func() {
		SetKyotoHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetKyotoHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsKyoto(tc.queryHeight))
		})
	}
}

func TestIsLugano(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetLuganoHeight()
	t.Cleanup(func() {
		SetLuganoHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetLuganoHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsLugano(tc.queryHeight))
		})
	}
}

func TestIsKarwar(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetKarwarHeight()
	t.Cleanup(func() {
		SetKarwarHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetKarwarHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsKarwar(tc.queryHeight))
		})
	}
}

func TestIsPurley(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetPurleyHeight()
	t.Cleanup(func() {
		SetPurleyHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetPurleyHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsPurley(tc.queryHeight))
		})
	}
}

// TestHeimdallConfig checks heimdall configs
func TestHeimdallConfig(t *testing.T) {
	// Not t.Parallel(): this test mutates package-level configs via InitTestHeimdallConfig

	// cli context
	cometBFTNode := "tcp://localhost:26657"
	viper.Set(CometBFTNodeFlag, cometBFTNode)
	viper.Set(flags.FlagLogLevel, "info")

	InitTestHeimdallConfig("")

	fmt.Println("Address", GetAddress())

	pubKey := GetPubKey()

	fmt.Println("PublicKey", pubKey.String())
}

func TestHeimdallConfigUpdateCometBFTConfig(t *testing.T) {
	t.Parallel()

	type testStruct struct {
		chain string
		viper string
		def   string
		value string
	}

	data := []testStruct{
		{chain: "mumbai", viper: "viper", def: "default", value: "viper"},
		{chain: "mumbai", viper: "viper", def: "", value: "viper"},
		{chain: "mumbai", viper: "", def: "default", value: "default"},
		{chain: "amoy", viper: "viper", def: "default", value: "viper"},
		{chain: "amoy", viper: "viper", def: "", value: "viper"},
		{chain: "amoy", viper: "", def: "default", value: "default"},
		{chain: "amoy", viper: "", def: "", value: DefaultAmoyTestnetSeeds},
		{chain: "mainnet", viper: "viper", def: "default", value: "viper"},
		{chain: "mainnet", viper: "viper", def: "", value: "viper"},
		{chain: "mainnet", viper: "", def: "default", value: "default"},
		{chain: "mainnet", viper: "", def: "", value: DefaultMainnetSeeds},
		{chain: "local", viper: "viper", def: "default", value: "viper"},
		{chain: "local", viper: "viper", def: "", value: "viper"},
		{chain: "local", viper: "", def: "default", value: "default"},
		{chain: "local", viper: "", def: "", value: ""},
	}

	oldConf := conf.Custom.Chain
	viperObj := viper.New()
	cometBFTConfig := cfg.DefaultConfig()

	for _, ts := range data {
		conf.Custom.Chain = ts.chain
		cometBFTConfig.P2P.Seeds = ts.def
		viperObj.Set(SeedsFlag, ts.viper)
		UpdateCometBFTConfig(cometBFTConfig, viperObj)

		if cometBFTConfig.P2P.Seeds != ts.value {
			t.Errorf("invalid UpdateCometBFTConfig, CometBFTConfig.P2P.Seeds not set correctly")
		}
	}

	conf.Custom.Chain = oldConf
}

// TestVerifyBorGRPCHashParityNilClients checks that verifyBorGRPCHashParity
// returns immediately without spawning a goroutine when either client is nil.
// The happy path (hashes match) and the mismatch path (log.Fatal) both require
// live Bor HTTP/gRPC servers and are integration-test only.
func TestVerifyBorGRPCHashParityNilClients(t *testing.T) {
	t.Parallel()

	// Dispatcher must return without panic and without spawning a goroutine
	// when either client is nil.
	verifyBorGRPCHashParity(t.Context(), nil, nil, time.Second)
}

// TestUpdateParityMismatchStreak covers the mismatch-streak state machine that gates log.Fatal on
// confirmed parity mismatches.
func TestUpdateParityMismatchStreak(t *testing.T) {
	t.Parallel()

	const limit = 3

	t.Run("transient failure resets streak", func(t *testing.T) {
		t.Parallel()
		next, fatal := updateParityMismatchStreak(2, false, limit)
		require.Equal(t, 0, next)
		require.False(t, fatal)
	})

	t.Run("single mismatch does not fatal", func(t *testing.T) {
		t.Parallel()
		next, fatal := updateParityMismatchStreak(0, true, limit)
		require.Equal(t, 1, next)
		require.False(t, fatal)
	})

	t.Run("mismatch below threshold does not fatal", func(t *testing.T) {
		t.Parallel()
		next, fatal := updateParityMismatchStreak(1, true, limit)
		require.Equal(t, 2, next)
		require.False(t, fatal)
	})

	t.Run("reaching threshold triggers fatal", func(t *testing.T) {
		t.Parallel()
		next, fatal := updateParityMismatchStreak(2, true, limit)
		require.Equal(t, 3, next)
		require.True(t, fatal)
	})

	t.Run("transient after mismatches resets cleanly", func(t *testing.T) {
		t.Parallel()
		// Simulate: mismatch, mismatch, transient-failure (reset), mismatch
		n, fatal := updateParityMismatchStreak(0, true, limit) // 0 -> 1
		require.Equal(t, 1, n)
		require.False(t, fatal)
		n, fatal = updateParityMismatchStreak(n, true, limit) // 1 -> 2
		require.Equal(t, 2, n)
		require.False(t, fatal)
		n, fatal = updateParityMismatchStreak(n, false, limit) // transient -> reset to 0
		require.Equal(t, 0, n)
		require.False(t, fatal)
		n, fatal = updateParityMismatchStreak(n, true, limit) // 0 -> 1 (not 3)
		require.Equal(t, 1, n)
		require.False(t, fatal)
	})

	t.Run("different streakLimit changes fatal threshold", func(t *testing.T) {
		t.Parallel()
		// Exercises streakLimit as a real parameter rather than a constant: with
		// a higher limit, a single mismatch must not fatal even when it would
		// under the standard limit=3.
		const higher = 5
		next, fatal := updateParityMismatchStreak(2, true, higher)
		require.Equal(t, 3, next)
		require.False(t, fatal, "limit=5 must not fatal at streak=3")

		next, fatal = updateParityMismatchStreak(4, true, higher)
		require.Equal(t, 5, next)
		require.True(t, fatal, "limit=5 must fatal at streak=5")
	})
}

func TestGetChainManagerAddressMigration(t *testing.T) {
	// Backup and defer restore for chainManagerAddressMigrations
	originalMigrations := make(map[string]map[int64]ChainManagerAddressMigration)
	for k, v := range chainManagerAddressMigrations {
		cp := make(map[int64]ChainManagerAddressMigration)
		for kk, vv := range v {
			cp[kk] = vv
		}
		originalMigrations[k] = cp
	}
	defer func() { chainManagerAddressMigrations = originalMigrations }()

	// Backup and defer restore for conf.Custom
	originalCustom := conf.Custom
	defer func() { conf.Custom = originalCustom }()

	// Back up and restore viper flags
	originalChain := viper.GetString(ChainFlag)
	defer viper.Set(ChainFlag, originalChain)

	// Set up the test
	newPolContractAddress := "0x0000000000000000000000000000000000001234"
	chainManagerAddressMigrations["mumbai"] = map[int64]ChainManagerAddressMigration{
		350: {PolTokenAddress: newPolContractAddress},
	}

	InitTestHeimdallConfig("mumbai")
	migration, found := GetChainManagerAddressMigration(350)
	if !found {
		t.Errorf("Expected migration to be found")
	}
	if migration.PolTokenAddress != newPolContractAddress {
		t.Errorf("Expected pol token address to be %s, got %s", newPolContractAddress, migration.PolTokenAddress)
	}

	// test for non-existing migration
	_, found = GetChainManagerAddressMigration(351)
	if found {
		t.Errorf("Expected migration to not be found")
	}

	// test for the non-existing chain
	conf.Custom.BorRPCUrl = ""
	conf.Custom.Chain = ""

	viper.Set(ChainFlag, "newChain")
	InitTestHeimdallConfig("newChain")

	_, found = GetChainManagerAddressMigration(350)
	if found {
		t.Errorf("Expected migration to not be found")
	}
}

// TestDecorateWithHeimdallFlags_BorGRPCFlags verifies that DecorateWithHeimdallFlags
// registers the BorGRPC flags so that the flag lookup and viper binding work.
func TestDecorateWithHeimdallFlags_BorGRPCFlags(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "test"}
	v := viper.New()
	log := logger.NewNopLogger()

	DecorateWithHeimdallFlags(cmd, v, log, "test")

	// Verify BorGRPCUrlFlag was registered
	flag := cmd.PersistentFlags().Lookup(BorGRPCUrlFlag)
	require.NotNil(t, flag, "BorGRPCUrlFlag must be registered by DecorateWithHeimdallFlags")
	require.Equal(t, BorGRPCUrlFlag, flag.Name)

	// Verify BorGRPCFlagFlag was registered.
	flag = cmd.PersistentFlags().Lookup(BorGRPCFlagFlag)
	require.NotNil(t, flag, "BorGRPCFlagFlag must be registered by DecorateWithHeimdallFlags")

	// Verify BorGRPCTokenFlag was registered.
	flag = cmd.PersistentFlags().Lookup(BorGRPCTokenFlag)
	require.NotNil(t, flag, "BorGRPCTokenFlag must be registered by DecorateWithHeimdallFlags")

	// Verify the viper binding works: set a value and retrieve via viper.
	require.NoError(t, cmd.PersistentFlags().Set(BorGRPCUrlFlag, "http://example.com:9090"))
	require.Equal(t, "http://example.com:9090", v.GetString(BorGRPCUrlFlag))
}

func TestIsNativeStaking(t *testing.T) {
	tests := []struct {
		name           string
		hardforkHeight int64
		queryHeight    int64
		want           bool
	}{
		{name: "dormant: height 0 stays false at height 0", hardforkHeight: 0, queryHeight: 0, want: false},
		{name: "dormant: height 0 stays false at large height", hardforkHeight: 0, queryHeight: 1_000_000, want: false},
		{name: "below hardfork height returns false", hardforkHeight: 100, queryHeight: 99, want: false},
		{name: "exact hardfork height returns true", hardforkHeight: 100, queryHeight: 100, want: true},
		{name: "above hardfork height returns true", hardforkHeight: 100, queryHeight: 101, want: true},
	}

	original := GetNativeStakingHeight()
	t.Cleanup(func() {
		SetNativeStakingHeight(original)
	})

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			SetNativeStakingHeight(tc.hardforkHeight)
			require.Equal(t, tc.want, IsNativeStaking(tc.queryHeight))
		})
	}
}

func TestLocalNativeStakingHeight(t *testing.T) {
	require.Zero(t, localNativeStakingHeight(), "unset leaves the fork dormant")

	for value, want := range map[string]int64{"250": 250, "0": 0, "": 0, "-1": 0, "1e3": 0, "abc": 0, "99999999999999999999": 0} {
		t.Setenv(NativeStakingHeightEnv, value)
		require.Equal(t, want, localNativeStakingHeight(), "value %q", value)
	}
}

func TestLocalAddress(t *testing.T) {
	const env = "HEIMDALL_TEST_LOCAL_ADDRESS"
	custom := "0x00000000000000000000000000000000000000Aa"

	require.Equal(t, DefaultPolygonStakingAddress, localAddress(env, DefaultPolygonStakingAddress), "unset falls back")
	for value, want := range map[string]string{custom: custom, "": "", "not-an-address": ""} {
		t.Setenv(env, value)
		require.Equal(t, want, localAddress(env, ""), "value %q", value)
	}

	originalStaking, originalHub := GetPolygonStakingAddress(), GetEventsHubAddress()
	t.Cleanup(func() {
		SetPolygonStakingAddress(originalStaking)
		SetEventsHubAddress(originalHub)
	})
	SetPolygonStakingAddress(custom)
	SetEventsHubAddress(DefaultPolygonStakingAddress)
	require.Equal(t, custom, GetPolygonStakingAddress())
	require.Equal(t, DefaultPolygonStakingAddress, GetEventsHubAddress())
}

func TestLegacyRootChain(t *testing.T) {
	original := IsLegacyRootChain()
	t.Cleanup(func() { SetLegacyRootChain(original) })

	SetLegacyRootChain(true)
	require.True(t, IsLegacyRootChain())
	SetLegacyRootChain(false)
	require.False(t, IsLegacyRootChain())
}
