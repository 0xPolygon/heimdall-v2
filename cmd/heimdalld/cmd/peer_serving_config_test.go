package heimdalld

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xPolygon/heimdall-v2/peerpolicy"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestPeerServingBurstConfig(t *testing.T) {
	defaults := peerpolicy.DefaultConfig()
	for _, tc := range []struct {
		name, config     string
		args             []string
		burst, peerBurst uint64
	}{
		{"omitted", "", nil, defaults.BurstBytes, defaults.PeerBurstBytes},
		{"config", "peer-serving-byte-burst = 6442450944\npeer-serving-peer-byte-burst = 268435456\n", nil, 6 << 30, 256 << 20},
		{"flag-override", "peer-serving-byte-burst = 6442450944\npeer-serving-peer-byte-burst = 268435456\n", []string{"--peer-serving-byte-burst=3221225472", "--peer-serving-peer-byte-burst=134217728"}, defaults.BurstBytes, defaults.PeerBurstBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, ctx, _ := servingContext(t, tc.args)
			ctx.Viper.SetConfigType("toml")
			require.NoError(t, ctx.Viper.ReadConfig(strings.NewReader(tc.config)))
			cfg := peerServingConfig(ctx)
			require.Equal(t, tc.burst, cfg.BurstBytes)
			require.Equal(t, tc.peerBurst, cfg.PeerBurstBytes)
			require.NoError(t, installPeerServing(cmd, ctx, prometheus.NewRegistry()))
		})
	}
}

func TestPeerServingPackagedBursts(t *testing.T) {
	for _, network := range []string{"amoy", "mainnet"} {
		t.Run(network, func(t *testing.T) {
			cmd, ctx, _ := servingContext(t, nil)
			ctx.Viper.SetConfigFile(filepath.Join("..", "..", "..", "packaging", "templates", "config", network, "config.toml"))
			require.NoError(t, ctx.Viper.ReadInConfig())
			cfg := peerServingConfig(ctx)
			require.True(t, ctx.Viper.InConfig("peer-serving-byte-burst"))
			require.True(t, ctx.Viper.InConfig("peer-serving-peer-byte-burst"))
			require.Equal(t, peerpolicy.DefaultConfig().BurstBytes, cfg.BurstBytes)
			require.Equal(t, peerpolicy.DefaultConfig().PeerBurstBytes, cfg.PeerBurstBytes)
			require.NoError(t, installPeerServing(cmd, ctx, prometheus.NewRegistry()))
		})
	}
}
