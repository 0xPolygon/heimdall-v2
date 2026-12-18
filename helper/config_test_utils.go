package helper

import (
	"github.com/cometbft/cometbft/crypto/secp256k1"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
)

// InitTestHeimdallConfig initializes test config for the unit tests
func InitTestHeimdallConfig(chain string) {
	customAppConf := CustomAppConfig{
		Config: *serverconfig.DefaultConfig(),
		Custom: GetDefaultHeimdallConfig(),
	}

	switch chain {
	case MumbaiChain:
		customAppConf.Custom.Chain = MumbaiChain
	case AmoyChain:
		customAppConf.Custom.Chain = AmoyChain
	case MainChain:
		customAppConf.Custom.Chain = MainChain
	}

	SetTestConfig(customAppConf)

	privKeyObject = secp256k1.GenPrivKey()
	pubKeyObject = privKeyObject.PubKey().(secp256k1.PubKey)
}

// SnapshotTestConfig returns a func that puts back the configuration and keys
// set when it was called, for a test that changes them to clean up with.
func SnapshotTestConfig() (restore func()) {
	prevConf, prevPriv, prevPub := conf, privKeyObject, pubKeyObject

	return func() { conf, privKeyObject, pubKeyObject = prevConf, prevPriv, prevPub }
}

// SetTestConfig sets test configuration
func SetTestConfig(cfg CustomAppConfig) {
	conf = cfg
}

// SetTestDisableMempoolReceiptPrefetch sets the disable_mempool_receipt_prefetch option.
func SetTestDisableMempoolReceiptPrefetch(disable bool) {
	conf.Custom.DisableMempoolReceiptPrefetch = disable
}

// SetTestPrivPubKey sets test the private and public keys for testing
func SetTestPrivPubKey(privKey secp256k1.PrivKey) {
	privKeyObject = privKey
	privKeyObject.PubKey()
	pubKey, ok := privKeyObject.PubKey().(secp256k1.PubKey)
	if !ok {
		panic("pub key is not of type secp256k1.PrivKey")
	}
	pubKeyObject = pubKey
}

// SetTestInitialHeight sets test the initial height for testing
func SetTestInitialHeight(height int64) {
	initialHeight = height
}

// HeaderReadsForTest returns how many root chain header reads c carries (started by a vote or
// by the CheckTx prefetch of a checkpoint ACK). For tests only.
func HeaderReadsForTest(c *ContractCaller) int { return c.carriedCountForTest(carryHeader) }

// ValidatorReadsForTest returns how many stake manager reads c carries. For tests only.
func ValidatorReadsForTest(c *ContractCaller) int { return c.carriedCountForTest(carryValidator) }

// CheckpointRootReadsForTest returns how many Bor root hash reads c carries. For tests only.
func CheckpointRootReadsForTest(c *ContractCaller) int { return c.carriedCountForTest(carryRootHash) }
