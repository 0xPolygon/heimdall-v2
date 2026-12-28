package heimdalld

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestInboundPeerIdleTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setting string
		want    time.Duration
	}{
		{"existing config", "", 10 * time.Minute},
		{"disabled", "inbound_peer_idle_timeout = '0s'", 0},
		{"custom", "inbound_peer_idle_timeout = '25m'", 25 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			v.SetConfigType("toml")
			require.NoError(t, v.ReadConfig(strings.NewReader("[p2p]\n"+tc.setting)))
			cfg := initCometBFTConfig()
			require.NoError(t, v.Unmarshal(cfg))
			require.Equal(t, tc.want, cfg.P2P.InboundPeerIdleTimeout)
		})
	}
	for _, network := range []string{"mainnet", "amoy"} {
		t.Run(network, func(t *testing.T) {
			v := viper.New()
			v.SetConfigFile(filepath.Join("..", "..", "..", "packaging", "templates", "config", network, "config.toml"))
			require.NoError(t, v.ReadInConfig())
			require.Equal(t, 10*time.Minute, v.GetDuration("p2p.inbound_peer_idle_timeout"))
		})
	}
}
