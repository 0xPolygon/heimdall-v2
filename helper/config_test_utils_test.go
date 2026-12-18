package helper

import (
	"testing"

	"github.com/cometbft/cometbft/crypto/secp256k1"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	"github.com/stretchr/testify/require"
)

func TestSnapshotTestConfigRestoresConfigAndKeys(t *testing.T) {
	outer := conf
	outerPriv, outerPub := privKeyObject, pubKeyObject
	t.Cleanup(func() { conf, privKeyObject, pubKeyObject = outer, outerPriv, outerPub })

	InitTestHeimdallConfig(AmoyChain)
	before, priv, pub := conf, privKeyObject, pubKeyObject

	restore := SnapshotTestConfig()

	changed := CustomAppConfig{Config: *serverconfig.DefaultConfig(), Custom: GetDefaultHeimdallConfig()}
	changed.Custom.Chain = MainChain
	SetTestConfig(changed)
	SetTestPrivPubKey(secp256k1.GenPrivKey())
	require.NotEqual(t, priv, privKeyObject)

	restore()

	require.Equal(t, before, conf)
	require.Equal(t, AmoyChain, GetConfig().Chain)
	require.Equal(t, priv, privKeyObject)
	require.Equal(t, pub, pubKeyObject)
}
