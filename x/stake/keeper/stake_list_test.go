package keeper_test

import (
	"cosmossdk.io/math"
	"github.com/ethereum/go-ethereum/common"

	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// stakeListEnv is a keeper past the fork with validators 1 and 2 registered on Ethereum.
func (s *KeeperTestSuite) stakeListEnv() *polygonEnv {
	env := s.setupPolygon()
	set := stakeSim.LoadRandomValidatorSet(s.Require(), 2, s.stakeKeeper, s.ctx, false, 0, 0)
	s.Require().NoError(s.stakeKeeper.UpdatePreviousBlockValidatorSetInStore(s.ctx, set))
	return env
}

// endBlockAt ends a block at height and returns the stake list as of its end.
func (e *polygonEnv) endBlockAt(height int64) types.StakeList {
	_, err := e.s.stakeKeeper.EndBlocker(e.s.ctx.WithBlockHeight(height))
	e.s.Require().NoError(err)
	list, err := e.s.stakeKeeper.StakeListAt(e.s.ctx, uint64(height))
	e.s.Require().NoError(err)
	return list
}

func (e *polygonEnv) validator(valID uint64) types.Validator {
	validator, err := e.s.stakeKeeper.GetValidatorFromValID(e.s.ctx, valID)
	e.s.Require().NoError(err)
	return validator
}

func (s *KeeperTestSuite) TestStakeListContents() {
	req := s.Require()
	env := s.stakeListEnv()
	pol := tenthsOfPOL
	height := int64(polygonForkHeight)
	next := func() types.StakeList { height++; return env.endBlockAt(height) }

	req.Empty(next().Entries, "with nothing staked on Polygon the list is empty")
	stored, err := s.stakeKeeper.GetStakeLists(s.ctx)
	req.NoError(err)
	req.Empty(stored, "and no list is stored")

	// validator 1, registered on Ethereum, gets Polygon stake and a migration in transit
	req.NoError(env.apply(env.migration(false, 1, 1, pol(40), pol(60))))
	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(25), pol(20))))
	list := next()
	req.Equal([]types.StakeListEntry{{ValidatorId: 1, Stake: pol(65), Migrated: pol(60)}}, comparable(list.Entries),
		"25 staked and 40 still in transit, with no signer for a validator registered on Ethereum")
	req.Equal([]types.ReflectedNonce{{ValId: 1, Nonce: 1}}, list.Nonces)
	req.Equal(uint64(height), list.FromHeight)

	// a validator registers on Polygon: it is reflected at once, and named once admitted
	keyA, keyB := newPubKey(), newPubKey()
	req.NoError(env.apply(env.register(1_000_000, 1, keyA)))
	list = next()
	req.Len(list.Entries, 1, "a validator waiting for admission is not named")
	req.Equal(uint64(1), list.ReflectedNonce(1_000_000))

	req.NoError(env.apply(env.stakeUpdate(1_000_000, 2, pol(50), math.ZeroInt())))
	list = next()
	entry, named := list.Entry(1_000_000)
	req.True(named)
	req.Equal(types.StakeListEntry{ValidatorId: 1_000_000, Stake: pol(50), Migrated: math.ZeroInt(), Signer: types.SignerAddress(keyA)}, comparable([]types.StakeListEntry{entry})[0])

	// a held signer change is reflected: the list gives the new key
	req.NoError(env.apply(env.signerUpdate(1_000_000, 3, keyA, keyB)))
	list = next()
	entry, _ = list.Entry(1_000_000)
	req.Equal(types.SignerAddress(keyB), entry.Signer)
	req.Equal(types.SignerAddress(keyA), env.validator(1_000_000).Signer, "the old key still signs")
	req.Equal(uint64(3), list.ReflectedNonce(1_000_000))

	// a held exit is reflected: the list drops the validator
	req.NoError(env.apply(env.exit(1_000_000, 4)))
	list = next()
	_, named = list.Entry(1_000_000)
	req.False(named)
	req.Equal(uint64(4), list.ReflectedNonce(1_000_000))

	// a validator that exited on Ethereum is not named, whatever is staked with it on Polygon
	req.NoError(env.apply(env.stakeUpdate(2, 1, pol(30), math.ZeroInt())))
	_, named = next().Entry(2)
	req.True(named)
	exited := env.validator(2)
	exited.EndEpoch, exited.VotingPower = 1, 0
	req.NoError(s.stakeKeeper.AddValidator(s.ctx, exited))
	_, named = next().Entry(2)
	req.False(named)
}

// comparable gives entries a form require.Equal can compare: equal amounts with one representation.
func comparable(entries []types.StakeListEntry) []types.StakeListEntry {
	out := make([]types.StakeListEntry, len(entries))
	for i, entry := range entries {
		entry.Stake = math.NewIntFromBigInt(entry.Stake.BigInt())
		entry.Migrated = math.NewIntFromBigInt(entry.Migrated.BigInt())
		out[i] = entry
	}
	return out
}

// A migrated validator's exit is reflected only once a signed list has given its signer.
func (s *KeeperTestSuite) TestStakeListMigratedValidatorExit() {
	req := s.Require()
	env := s.stakeListEnv()
	pol := tenthsOfPOL

	signer := env.validator(1).Signer
	req.NoError(env.apply(env.migration(true, 1, 1, math.ZeroInt(), pol(100))))
	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(100), pol(100))))
	req.NoError(env.apply(env.exit(1, 2)))

	list := env.endBlockAt(polygonForkHeight + 1)
	entry, named := list.Entry(1)
	req.True(named, "the list keeps naming it, with its signer")
	req.Equal(signer, entry.Signer)
	req.Equal(uint64(1), list.ReflectedNonce(1), "and reflects its events up to the exit only")

	// the checkpoint that carries this list is signed
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, list))
	stake := env.stake(1)
	req.True(stake.SignerListed)
	req.Equal(uint64(2), stake.PendingExitNonce, "the exit is still held")

	list = env.endBlockAt(polygonForkHeight + 2)
	_, named = list.Entry(1)
	req.False(named, "the next list drops it")
	req.Equal(uint64(2), list.ReflectedNonce(1))

	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, list))
	req.True(env.stake(1).Exited)
	req.Zero(env.validator(1).VotingPower)
}

func (s *KeeperTestSuite) TestStakeListSnapshots() {
	req := s.Require()
	env := s.setupPolygon()
	s.seedDivergedStore()
	pol := tenthsOfPOL
	heights := func() []uint64 {
		lists, err := s.stakeKeeper.GetStakeLists(s.ctx)
		req.NoError(err)
		var from []uint64
		for _, list := range lists {
			from = append(from, list.FromHeight)
		}
		return from
	}
	at := func(height uint64) types.StakeList {
		list, err := s.stakeKeeper.StakeListAt(s.ctx, height)
		req.NoError(err)
		return list
	}

	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(10), math.ZeroInt())))
	env.endBlockAt(110)
	env.endBlockAt(111)
	req.Equal([]uint64{110}, heights(), "a block that changes nothing stores nothing")
	req.Empty(at(109).Entries, "before the first list there was nothing on Polygon")
	req.Equal(uint64(110), at(110).FromHeight)
	req.Equal(uint64(110), at(500).FromHeight, "a list holds until a later one replaces it")

	req.NoError(env.apply(env.stakeUpdate(1, 2, pol(20), math.ZeroInt())))
	env.endBlockAt(112)
	req.Equal([]uint64{110, 112}, heights(), "the list as of the previous block is kept for a checkpoint in flight")
	req.Equal(pol(10).String(), at(111).Entries[0].Stake.String())
	req.Equal(pol(20).String(), at(112).Entries[0].Stake.String())

	// block 113 applies a checkpoint voted on in block 112 with the list as of 111, and is the
	// last block that can
	env.endBlockAt(113)
	req.Equal([]uint64{112}, heights())

	// two blocks in a row change the list: the one in between is kept for one more block
	req.NoError(env.apply(env.stakeUpdate(1, 3, pol(30), math.ZeroInt())))
	env.endBlockAt(114)
	req.Equal([]uint64{112, 114}, heights())
	req.NoError(env.apply(env.stakeUpdate(1, 4, pol(10), math.ZeroInt())))
	env.endBlockAt(115)
	req.Equal([]uint64{114, 115}, heights(), "a list that goes back to an earlier content is a new list")

	exported := s.stakeKeeper.ExportGenesis(s.ctx)
	req.NoError(exported.Validate())
	s.SetupTest()
	s.stakeKeeper.InitGenesis(s.ctx, exported)
	req.Equal([]uint64{114, 115}, heights())
}

func (s *KeeperTestSuite) TestApplySignedStakeList() {
	req := s.Require()
	env := s.stakeListEnv()
	pol := tenthsOfPOL
	height := int64(polygonForkHeight)
	next := func() types.StakeList { height++; return env.endBlockAt(height) }

	keyA, keyB, keyC := newPubKey(), newPubKey(), newPubKey()
	for i, key := range [][]byte{keyA, keyC} {
		id := uint64(1_000_000 + i)
		req.NoError(env.apply(env.register(id, 1, key)))
		req.NoError(env.apply(env.stakeUpdate(id, 2, pol(50), math.ZeroInt())))
	}
	next()
	records := len(s.statusRecords())

	// validator 1000000 changes its signer: held until a checkpoint with the new key is signed
	req.NoError(env.apply(env.signerUpdate(1_000_000, 3, keyA, keyB)))
	withNewKey := next()
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, withNewKey))
	validator := env.validator(1_000_000)
	req.Equal(types.SignerAddress(keyB), validator.Signer)
	req.Equal(keyB, validator.PubKey)
	req.Equal(int64(5), validator.VotingPower)
	stake := env.stake(1_000_000)
	req.Empty(stake.PendingSignerPubKey)
	req.Zero(stake.PendingSignerNonce)
	next()
	req.Len(s.statusRecords(), records, "a signer change keeps the validator in the set")
	set, err := s.stakeKeeper.GetValidatorSet(s.ctx)
	req.NoError(err)
	req.True(set.HasAddress(types.SignerAddress(keyB)))
	req.False(set.HasAddress(types.SignerAddress(keyA)))

	// applying the same list again changes nothing
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, withNewKey))
	req.Equal(types.SignerAddress(keyB), env.validator(1_000_000).Signer)

	// a list signed before the change was read does not make it effective
	req.NoError(env.apply(env.signerUpdate(1_000_001, 3, keyC, newPubKey())))
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, withNewKey))
	req.Equal(types.SignerAddress(keyC), env.validator(1_000_001).Signer)
	req.NotEmpty(env.stake(1_000_001).PendingSignerPubKey)

	// a held change to a key that has been taken meanwhile is dropped
	taken := env.stake(1_000_001)
	taken.PendingSignerPubKey = keyB
	req.NoError(s.stakeKeeper.SetValidatorStake(s.ctx, taken))
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, next()))
	req.Equal(types.SignerAddress(keyC), env.validator(1_000_001).Signer)
	req.Empty(env.stake(1_000_001).PendingSignerPubKey)

	// validator 1000000 exits: in effect once a checkpoint whose list drops it is signed
	req.NoError(env.apply(env.exit(1_000_000, 4)))
	withoutIt := next()
	req.Equal(int64(5), env.validator(1_000_000).VotingPower, "it keeps signing meanwhile")
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, withoutIt))
	stake = env.stake(1_000_000)
	req.True(stake.Exited)
	req.Zero(stake.PendingExitNonce)
	req.Zero(env.validator(1_000_000).VotingPower)
	next()
	last := s.statusRecords()
	req.Equal([]types.ValidatorStatus{{ValidatorId: 1_000_000, InSet: false}}, last[len(last)-1].Validators)
}

func (s *KeeperTestSuite) TestAcceptStakeList() {
	req := s.Require()
	env := s.stakeListEnv()
	pol := tenthsOfPOL

	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(10), math.ZeroInt())))
	req.NoError(env.apply(env.register(1_000_000, 1, newPubKey())))
	first := env.endBlockAt(polygonForkHeight + 1)
	records := len(s.statusRecords())

	req.NoError(env.apply(env.stakeUpdate(1, 2, pol(20), math.ZeroInt())))
	second := env.endBlockAt(polygonForkHeight + 2)
	req.Len(s.statusRecords(), records, "an applied event alone is no status change")

	// Ethereum accepts the checkpoint that carries the second list
	req.NoError(s.stakeKeeper.AcceptStakeList(s.ctx, second))
	req.Equal(uint64(2), env.stake(1).AcceptedNonce)
	env.endBlockAt(polygonForkHeight + 3)
	last := s.statusRecords()
	req.Len(last, records+1)
	req.Equal([]types.ValidatorStatus{
		{ValidatorId: 1, InSet: true, AcceptedNonce: 2},
		{ValidatorId: 1_000_000, InSet: false, AcceptedNonce: 1},
	}, last[len(last)-1].Validators, "a validator not in the set still learns its accepted nonce")

	// an older list never moves a nonce back, and nothing new is reported
	req.NoError(s.stakeKeeper.AcceptStakeList(s.ctx, first))
	req.Equal(uint64(2), env.stake(1).AcceptedNonce)
	env.endBlockAt(polygonForkHeight + 4)
	req.Len(s.statusRecords(), records+1)
}

func (s *KeeperTestSuite) TestCheckpointWeights() {
	req := s.Require()
	env := s.stakeListEnv()
	pol := tenthsOfPOL
	height := int64(polygonForkHeight)
	next := func() types.StakeList { height++; return env.endBlockAt(height) }
	weights := func(usesList bool, accepted types.StakeList) map[string]string {
		var list *types.StakeList
		if usesList {
			list = &accepted
		}
		signerWeights, err := s.stakeKeeper.CheckpointWeights(s.ctx, list)
		req.NoError(err)
		out := make(map[string]string, len(signerWeights))
		for _, w := range signerWeights {
			out[common.HexToAddress(w.Signer).Hex()] = w.Weight.String()
		}
		return out
	}
	hex := func(signer string) string { return common.HexToAddress(signer).Hex() }
	ethereum := func(valID uint64) math.Int {
		return math.NewInt(env.validator(valID).VotingPower).Mul(math.NewIntWithDecimal(1, 18))
	}
	signer1, signer2 := hex(env.validator(1).Signer), hex(env.validator(2).Signer)
	stake1, stake2 := ethereum(1), ethereum(2)

	req.Equal(map[string]string{signer1: stake1.String(), signer2: stake2.String()}, weights(false, types.StakeList{}),
		"before Ethereum uses the list it counts its own ledger")

	// validator 1: 6 POL migrate, 2.5 land, and 1 more is delegated on Polygon
	req.NoError(env.apply(env.migration(false, 1, 1, stake1.Sub(pol(60)), pol(60))))
	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(35), pol(25))))
	// a validator registered on Polygon, with a held signer change
	keyA, keyB := newPubKey(), newPubKey()
	req.NoError(env.apply(env.register(1_000_000, 1, keyA)))
	req.NoError(env.apply(env.stakeUpdate(1_000_000, 2, pol(50), math.ZeroInt())))
	accepted := next()
	req.NoError(env.apply(env.signerUpdate(1_000_000, 3, keyA, keyB)))

	req.Equal(map[string]string{signer1: stake1.Sub(pol(60)).String(), signer2: stake2.String()}, weights(false, accepted),
		"still the ledger alone, which the migration has left")

	// Ethereum's ledger and migrated record, minus what the list says was recorded, plus the list's stake
	req.Equal(map[string]string{
		signer1:                        stake1.Add(pol(10)).String(),
		signer2:                        stake2.String(),
		hex(types.SignerAddress(keyA)): pol(50).String(),
	}, weights(true, accepted), "the list accepted before the signer change still gives the old key")

	// a migration Heimdall read after the accepted list was built is counted in full
	req.NoError(env.apply(env.migration(false, 1, 2, stake1.Sub(pol(80)), pol(20))))
	req.Equal(stake1.Add(pol(10)).String(), weights(true, accepted)[signer1])

	// the next list gives the new key
	withNewKey := next()
	req.Equal(pol(50).String(), weights(true, withNewKey)[hex(types.SignerAddress(keyB))])

	// a validator registered on Polygon counts only while the list names it
	req.NotContains(weights(true, types.StakeList{}), hex(types.SignerAddress(keyA)))
	req.Equal(stake1.String(), weights(true, types.StakeList{})[signer1], "a validator the list does not name counts at its ledger and migrated record")

	// a migrated validator whose signer a list has given counts only while named, too
	req.NoError(env.apply(env.migration(true, 2, 1, math.ZeroInt(), stake2)))
	req.Equal(stake2.String(), weights(true, types.StakeList{})[signer2], "until a list gives its signer, Ethereum's records count it")
	withMigrated := next()
	req.NoError(s.stakeKeeper.ApplySignedStakeList(s.ctx, withMigrated))
	req.NotContains(weights(true, types.StakeList{}), signer2)
	req.Equal(stake2.String(), weights(true, withMigrated)[signer2])

	// a validator that exited on Ethereum counts for nothing, whatever the list says
	exited := env.validator(1)
	exited.EndEpoch, exited.VotingPower = 1, 0
	req.NoError(s.stakeKeeper.AddValidator(s.ctx, exited))
	req.NotContains(weights(true, withMigrated), signer1)
	req.NotContains(weights(false, withMigrated), signer1)
}
