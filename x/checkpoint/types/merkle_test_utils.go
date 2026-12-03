package types

import "github.com/0xPolygon/heimdall-v2/common/cache"

// ResetValidationCaches drops the Bor answers IsValidCheckpoint cached, for a
// test whose contract caller must be queried. Not safe while checkpoints are
// being validated.
func ResetValidationCaches() {
	rootCache = cache.NewCache[[]byte](defaultTTL)
	existsCache = cache.NewCache[bool](defaultTTL)
}
