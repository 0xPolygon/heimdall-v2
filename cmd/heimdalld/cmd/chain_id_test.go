package heimdalld

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"cosmossdk.io/log"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/spf13/cast"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
)

func TestWithKnownChainID(t *testing.T) {
	tests := []struct {
		name     string
		chain    string
		explicit string
		want     string
	}{
		{name: "mainnet", chain: helper.MainChain, want: "heimdallv2-137"},
		{name: "amoy", chain: helper.AmoyChain, want: "heimdallv2-80002"},
		{name: "mumbai falls back to genesis", chain: helper.MumbaiChain, want: ""},
		{name: "devnet falls back to genesis", chain: "devnet", want: ""},
		{name: "explicit chain-id wins on mainnet", chain: helper.MainChain, explicit: "custom-1", want: "custom-1"},
		{name: "explicit chain-id kept on devnet", chain: "devnet", explicit: "custom-2", want: "custom-2"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			v.Set("other-key", "other-value")
			if tc.explicit != "" {
				v.Set(flags.FlagChainID, tc.explicit)
			}

			opts := withKnownChainID(v, tc.chain)

			require.Equal(t, tc.want, cast.ToString(opts.Get(flags.FlagChainID)))
			require.Equal(t, "other-value", opts.Get("other-key"))
		})
	}
}

func newServerViper(home string) *viper.Viper {
	v := viper.New()
	v.Set(flags.FlagHome, home)
	v.Set(server.FlagPruning, "default")

	return v
}

func TestKnownChainSkipsGenesisRead(t *testing.T) {
	v := newServerViper(t.TempDir())

	require.PanicsWithError(t, "open "+filepath.Join(cast.ToString(v.Get(flags.FlagHome)), "config", "genesis.json")+": no such file or directory",
		func() { server.DefaultBaseappOptions(v) }, "without a genesis file the SDK fallback must fail")

	bApp := baseapp.NewBaseApp("test", log.NewNopLogger(), dbm.NewMemDB(), nil,
		server.DefaultBaseappOptions(withKnownChainID(v, helper.MainChain))...)
	require.Equal(t, "heimdallv2-137", bApp.ChainID())
}

func TestUnknownChainStillReadsGenesis(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "config"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, "config", "genesis.json"), []byte(`{"chain_id":"devnet-42"}`), 0o600))

	v := newServerViper(home)

	bApp := baseapp.NewBaseApp("test", log.NewNopLogger(), dbm.NewMemDB(), nil,
		server.DefaultBaseappOptions(withKnownChainID(v, "devnet"))...)
	require.Equal(t, "devnet-42", bApp.ChainID())
}

type statusNode struct {
	client.CometRPC
	network string
	err     error
}

func (n statusNode) Status(context.Context) (*coretypes.ResultStatus, error) {
	if n.err != nil {
		return nil, n.err
	}

	status := &coretypes.ResultStatus{}
	status.NodeInfo.Network = n.network

	return status, nil
}

func TestVerifyAssumedChainID(t *testing.T) {
	tests := []struct {
		name     string
		chain    string
		explicit string
		node     client.CometRPC
		wantErr  string
	}{
		{name: "mainnet genesis matches", chain: helper.MainChain, node: statusNode{network: "heimdallv2-137"}},
		{name: "amoy genesis matches", chain: helper.AmoyChain, node: statusNode{network: "heimdallv2-80002"}},
		{name: "mainnet default on another network", chain: helper.MainChain, node: statusNode{network: "devnet-42"}, wantErr: `genesis chain-id is "devnet-42"`},
		{name: "amoy setting on mainnet genesis", chain: helper.AmoyChain, node: statusNode{network: "heimdallv2-137"}, wantErr: `implies chain-id "heimdallv2-80002"`},
		{name: "status error", chain: helper.MainChain, node: statusNode{err: errors.New("boom")}, wantErr: "boom"},
		{name: "no node client", chain: helper.MainChain},
		{name: "devnet is not checked", chain: "devnet", node: statusNode{network: "anything"}},
		{name: "explicit chain-id is not checked", chain: helper.MainChain, explicit: "custom-1", node: statusNode{network: "anything"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			if tc.explicit != "" {
				v.Set(flags.FlagChainID, tc.explicit)
			}

			err := verifyAssumedChainID(context.Background(), tc.node, v, tc.chain)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
