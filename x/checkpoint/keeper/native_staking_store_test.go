package keeper_test

import (
	"testing"

	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	cosmosTestutil "github.com/cosmos/cosmos-sdk/testutil"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	checkpointKeeper "github.com/0xPolygon/heimdall-v2/x/checkpoint/keeper"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
)

// An unreadable record fails the query: the bridge must not submit a checkpoint on a partial
// answer.
func TestQuerySignedCheckpointsUnreadableStore(t *testing.T) {
	undecodable := []byte{0xff}

	for name, storeKey := range map[string][]byte{
		"signed checkpoint":   append(types.SignedCheckpointPrefixKey.Bytes(), 'a'),
		"accepted stake list": types.AcceptedStakeListPrefixKey.Bytes(),
	} {
		t.Run(name, func(t *testing.T) {
			key := storetypes.NewKVStoreKey(types.StoreKey)
			ctx := cosmosTestutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx
			storeService := runtime.NewKVStoreService(key)
			keeper := checkpointKeeper.NewKeeper(moduletestutil.MakeTestEncodingConfig().Codec, storeService, authtypes.NewModuleAddress(govtypes.ModuleName).String(), nil, nil, nil, nil)
			queryServer := checkpointKeeper.NewQueryServer(&keeper)

			res, err := queryServer.GetSignedCheckpoints(ctx, &types.QuerySignedCheckpointsRequest{})
			require.NoError(t, err)
			require.Empty(t, res.SignedCheckpoints)
			require.Nil(t, res.AcceptedStakeList)

			require.NoError(t, storeService.OpenKVStore(ctx).Set(storeKey, undecodable))
			res, err = queryServer.GetSignedCheckpoints(ctx, &types.QuerySignedCheckpointsRequest{})
			require.Equal(t, codes.Internal, status.Code(err))
			require.Nil(t, res)
		})
	}
}
