package heimdalld

import (
	"context"
	"fmt"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	"github.com/spf13/cast"

	"github.com/0xPolygon/heimdall-v2/helper"
)

// knownChainAppOptions answers the chain-id lookup for a public network, so the SDK does
// not fall back to reading it from genesis.json. On mainnet that fallback decodes the whole
// app_state (chain_id sorts after it) and costs tens of seconds and several GB at startup.
type knownChainAppOptions struct {
	servertypes.AppOptions
	chainID string
}

func (o knownChainAppOptions) Get(key string) interface{} {
	if key == flags.FlagChainID {
		return o.chainID
	}

	return o.AppOptions.Get(key)
}

// assumedChainID is the chain-id newApp supplies instead of parsing genesis, or "" when it
// leaves the lookup to the SDK: an operator-set chain-id or a chain other than mainnet/amoy.
func assumedChainID(appOpts servertypes.AppOptions, chain string) string {
	if cast.ToString(appOpts.Get(flags.FlagChainID)) != "" {
		return ""
	}

	return helper.KnownChainID(chain)
}

func withKnownChainID(appOpts servertypes.AppOptions, chain string) servertypes.AppOptions {
	chainID := assumedChainID(appOpts, chain)
	if chainID == "" {
		return appOpts
	}

	return knownChainAppOptions{AppOptions: appOpts, chainID: chainID}
}

// verifyAssumedChainID stops startup when the chain-id newApp assumed differs from the one in
// the node's genesis, e.g. chain left at its mainnet default on another network. With a wrong
// chain-id no vote extension or signed commit would ever verify.
func verifyAssumedChainID(ctx context.Context, node client.CometRPC, appOpts servertypes.AppOptions, chain string) error {
	expected := assumedChainID(appOpts, chain)
	if expected == "" || node == nil {
		return nil
	}

	status, err := node.Status(ctx)
	if err != nil {
		return fmt.Errorf("failed to read the node status to check the chain-id: %w", err)
	}

	if status.NodeInfo.Network != expected {
		return fmt.Errorf("chain %q implies chain-id %q but the genesis chain-id is %q: fix the chain setting in app.toml",
			chain, expected, status.NodeInfo.Network)
	}

	return nil
}
