package keeper_test

import (
	"context"
	"errors"
	"math/big"

	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/golang/mock/gomock"

	"github.com/0xPolygon/heimdall-v2/contracts/eventshub"
	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
	"github.com/0xPolygon/heimdall-v2/contracts/stakinginfo"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/helper/mocks"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	milestoneTypes "github.com/0xPolygon/heimdall-v2/x/milestone/types"
	stakeKeeper "github.com/0xPolygon/heimdall-v2/x/stake/keeper"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const polygonForkHeight = 100

var eventsHub = common.HexToAddress("0x00000000000000000000000000000000000000e5")

var polygonRelayer = common.HexToAddress("0x00000000000000000000000000000000000000f1").Hex()

type (
	polygonRegistered    = polygonstaking.PolygonstakingValidatorRegistered
	polygonSignerUpdated = polygonstaking.PolygonstakingSignerUpdated
	polygonExited        = polygonstaking.PolygonstakingValidatorExited
	polygonStakeUpdate   = polygonstaking.PolygonstakingStakeUpdate
)

// borFake is the Bor node behind the stake keeper: it serves the receipts and headers a test
// plants, and decodes their logs with the real bindings.
type borFake struct {
	*mocks.IContractCaller
	decoder    *helper.ContractCaller
	receipts   map[common.Hash]*ethTypes.Receipt
	headers    map[uint64]*ethTypes.Header
	receiptErr error

	// receipts of Ethereum transactions, all taken as confirmed
	ethereumReceipts map[common.Hash]*ethTypes.Receipt
	// how many logs were handed to a migration decoder
	migrationDecodes int
}

func (f *borFake) GetConfirmedTxReceipt(_ context.Context, hash common.Hash, _ uint64) (*ethTypes.Receipt, error) {
	return f.ethereumReceipts[hash], nil
}

func (f *borFake) DecodeValidatorStakeUpdateEvent(a string, r *ethTypes.Receipt, i uint64) (*stakinginfo.StakinginfoStakeUpdate, error) {
	return f.decoder.DecodeValidatorStakeUpdateEvent(a, r, i)
}

func (f *borFake) DecodeStakeMigratedEvent(a string, r *ethTypes.Receipt, i uint64) (*eventshub.EventshubStakeMigrated, error) {
	f.migrationDecodes++
	return f.decoder.DecodeStakeMigratedEvent(a, r, i)
}

func (f *borFake) DecodeValidatorMigratedEvent(a string, r *ethTypes.Receipt, i uint64) (*eventshub.EventshubValidatorMigrated, error) {
	return f.decoder.DecodeValidatorMigratedEvent(a, r, i)
}

func (f *borFake) GetBorTxReceipt(hash common.Hash) (*ethTypes.Receipt, error) {
	return f.receipts[hash], f.receiptErr
}

func (f *borFake) GetBorChainBlock(_ context.Context, number *big.Int) (*ethTypes.Header, error) {
	header, ok := f.headers[number.Uint64()]
	if !ok {
		return nil, errors.New("unknown block")
	}
	return header, nil
}

func (f *borFake) DecodePolygonValidatorRegisteredEvent(a string, r *ethTypes.Receipt, i uint64) (*polygonRegistered, error) {
	return f.decoder.DecodePolygonValidatorRegisteredEvent(a, r, i)
}

func (f *borFake) DecodePolygonSignerUpdatedEvent(a string, r *ethTypes.Receipt, i uint64) (*polygonSignerUpdated, error) {
	return f.decoder.DecodePolygonSignerUpdatedEvent(a, r, i)
}

func (f *borFake) DecodePolygonValidatorExitedEvent(a string, r *ethTypes.Receipt, i uint64) (*polygonExited, error) {
	return f.decoder.DecodePolygonValidatorExitedEvent(a, r, i)
}

func (f *borFake) DecodePolygonStakeUpdateEvent(a string, r *ethTypes.Receipt, i uint64) (*polygonStakeUpdate, error) {
	return f.decoder.DecodePolygonStakeUpdateEvent(a, r, i)
}

// polygonEnv is a stake keeper past the native staking fork, with a fake Bor and a milestone
// that has finalized every block up to finalized.
type polygonEnv struct {
	s         *KeeperTestSuite
	bor       *borFake
	contract  common.Address
	finalized uint64
	events    uint64
}

func (s *KeeperTestSuite) setupPolygon() *polygonEnv {
	decoder, err := helper.NewContractCaller()
	s.Require().NoError(err)

	env := &polygonEnv{
		s:         s,
		contract:  common.HexToAddress(helper.DefaultPolygonStakingAddress),
		finalized: 1000,
		bor: &borFake{
			IContractCaller: s.contractCaller,
			decoder:         decoder,
			receipts:        map[common.Hash]*ethTypes.Receipt{},
			headers:         map[uint64]*ethTypes.Header{},

			ethereumReceipts: map[common.Hash]*ethTypes.Receipt{},
		},
	}
	s.stakeKeeper.SetContractCaller(env.bor)

	milestoneKeeper := stakeSim.NewMockMilestoneKeeper(gomock.NewController(s.T()))
	milestoneKeeper.EXPECT().GetLastMilestone(gomock.Any()).AnyTimes().DoAndReturn(func(context.Context) (*milestoneTypes.Milestone, error) {
		if env.finalized == 0 {
			return nil, milestoneTypes.ErrNoMilestoneFound
		}
		return &milestoneTypes.Milestone{EndBlock: env.finalized}, nil
	})
	s.stakeKeeper.SetMilestoneKeeper(milestoneKeeper)
	s.checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	helper.SetNativeStakingHeight(polygonForkHeight)
	helper.SetPolygonStakingAddress(env.contract.Hex())
	helper.SetEventsHubAddress(eventsHub.Hex())
	s.T().Cleanup(func() {
		helper.SetNativeStakingHeight(0)
		helper.SetPolygonStakingAddress("")
		helper.SetEventsHubAddress("")
	})

	return env
}

// plant puts one event of the staking contract in a block of the fake Bor and returns the hash
// of its transaction. Each event gets its own block and log index.
func (e *polygonEnv) plant(name string, indexed []common.Hash, nonIndexed ...any) (txHash []byte, blockNumber, logIndex uint64) {
	e.events++
	blockNumber, logIndex = 500+e.events, e.events

	event := e.bor.decoder.PolygonStakingABI.Events[name]
	data, err := event.Inputs.NonIndexed().Pack(nonIndexed...)
	e.s.Require().NoError(err)

	header := &ethTypes.Header{Number: new(big.Int).SetUint64(blockNumber), Extra: []byte(name)}
	hash := common.BigToHash(new(big.Int).SetUint64(0xabc000 + e.events))
	e.bor.headers[blockNumber] = header
	e.bor.receipts[hash] = &ethTypes.Receipt{
		Status:      ethTypes.ReceiptStatusSuccessful,
		BlockNumber: header.Number,
		BlockHash:   header.Hash(),
		Logs: []*ethTypes.Log{{
			Address: e.contract,
			Topics:  append([]common.Hash{event.ID}, indexed...),
			Data:    data,
			Index:   uint(logIndex),
		}},
	}

	return hash.Bytes(), blockNumber, logIndex
}

func idTopic(n uint64) common.Hash { return common.BigToHash(new(big.Int).SetUint64(n)) }

func signerTopic(pubKey []byte) common.Hash {
	return common.BytesToHash(common.HexToAddress(types.SignerAddress(pubKey)).Bytes())
}

func (e *polygonEnv) stakeUpdate(valID, nonce uint64, stake, landed math.Int) *types.MsgPolygonStakeUpdate {
	txHash, block, logIndex := e.plant(helper.StakeUpdateEvent, []common.Hash{idTopic(valID), idTopic(nonce)}, stake.BigInt(), landed.BigInt())
	return types.NewMsgPolygonStakeUpdate(polygonRelayer, valID, stake, landed, txHash, logIndex, block, nonce)
}

func (e *polygonEnv) register(valID, nonce uint64, pubKey []byte) *types.MsgPolygonValidatorRegister {
	txHash, block, logIndex := e.plant(helper.ValidatorRegisteredEvent, []common.Hash{idTopic(valID), signerTopic(pubKey)}, new(big.Int).SetUint64(nonce), pubKey[1:])
	return types.NewMsgPolygonValidatorRegister(polygonRelayer, valID, pubKey, txHash, logIndex, block, nonce)
}

func (e *polygonEnv) signerUpdate(valID, nonce uint64, oldPubKey, newPubKey []byte) *types.MsgPolygonSignerUpdate {
	txHash, block, logIndex := e.plant(helper.SignerUpdatedEvent, []common.Hash{idTopic(valID), signerTopic(oldPubKey), signerTopic(newPubKey)}, new(big.Int).SetUint64(nonce), newPubKey[1:])
	return types.NewMsgPolygonSignerUpdate(polygonRelayer, valID, newPubKey, txHash, logIndex, block, nonce)
}

func (e *polygonEnv) exit(valID, nonce uint64) *types.MsgPolygonValidatorExit {
	txHash, block, logIndex := e.plant(helper.ValidatorExitedEvent, []common.Hash{idTopic(valID)}, new(big.Int).SetUint64(nonce))
	return types.NewMsgPolygonValidatorExit(polygonRelayer, valID, txHash, logIndex, block, nonce)
}

// vote runs the side handler at the fork height.
func (e *polygonEnv) vote(msg sdk.Msg) sidetxs.Vote {
	return e.s.sideHandler(e.s.ctx.WithBlockHeight(polygonForkHeight), msg)
}

// apply runs the post-handler for a transaction voted on at the fork height.
func (e *polygonEnv) apply(msg sdk.Msg) error {
	return e.s.sideMsgCfg.GetPostHandler(msg)(e.s.ctx.WithBlockHeight(polygonForkHeight+1), msg, sidetxs.Vote_VOTE_YES)
}

func (e *polygonEnv) stake(valID uint64) types.ValidatorStake {
	stake, err := e.s.stakeKeeper.GetValidatorStake(e.s.ctx, valID)
	e.s.Require().NoError(err)
	return stake
}

func (e *polygonEnv) endBlock() {
	_, err := e.s.stakeKeeper.EndBlocker(e.s.ctx.WithBlockHeight(polygonForkHeight + 1))
	e.s.Require().NoError(err)
}

func (e *polygonEnv) pending() []uint64 {
	pending, err := e.s.stakeKeeper.GetPendingValidators(e.s.ctx)
	e.s.Require().NoError(err)

	ids := make([]uint64, 0, len(pending))
	for _, p := range pending {
		ids = append(ids, p.ValId)
	}
	return ids
}

func newPubKey() []byte { return secp256k1.GenPrivKey().PubKey().Bytes() }

func (s *KeeperTestSuite) TestSideHandlePolygonStakingMsg() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)

	yes, no := sidetxs.Vote_VOTE_YES, sidetxs.Vote_VOTE_NO
	pol := tenthsOfPOL

	// validator 1 has had one Polygon event and 3 POL recorded as migrated, of which 1 landed
	stake := env.stake(1)
	stake.PolygonNonce, stake.Migrated, stake.Landed = 1, pol(30), pol(10)
	req.NoError(s.stakeKeeper.SetValidatorStake(s.ctx, stake))

	s.Run("stake update", func() {
		req.Equal(yes, env.vote(env.stakeUpdate(1, 2, pol(55), pol(30))), "everything migrated has landed")
		req.Equal(yes, env.vote(env.stakeUpdate(1, 2, math.ZeroInt(), pol(10))), "an empty pool is a valid update")
		req.Equal(no, env.vote(env.stakeUpdate(1, 2, pol(55), pol(31))), "more landed than Heimdall has read as migrated")
		req.Equal(no, env.vote(env.stakeUpdate(1, 2, pol(55), pol(9))), "landed POL never goes down")
		req.Equal(no, env.vote(env.stakeUpdate(1, 1, pol(55), pol(30))), "stale nonce")
		req.Equal(no, env.vote(env.stakeUpdate(1, 3, pol(55), pol(30))), "nonce past the next one")
		req.Equal(no, env.vote(env.stakeUpdate(1, 2, types.MaxValidatorStake, pol(30))), "total above the maximum")
	})

	s.Run("message that differs from the event", func() {
		for name, mutate := range map[string]func(*types.MsgPolygonStakeUpdate){
			"validator": func(m *types.MsgPolygonStakeUpdate) { m.ValId = 2; m.Nonce = 1 },
			"stake":     func(m *types.MsgPolygonStakeUpdate) { m.Stake = pol(56) },
			"landed":    func(m *types.MsgPolygonStakeUpdate) { m.Landed = pol(29) },
			"log index": func(m *types.MsgPolygonStakeUpdate) { m.LogIndex++ },
			"tx hash":   func(m *types.MsgPolygonStakeUpdate) { m.TxHash = common.Hash{9}.Bytes() },
			"block":     func(m *types.MsgPolygonStakeUpdate) { m.BlockNumber++ },
			"no nonce":  func(m *types.MsgPolygonStakeUpdate) { m.Nonce = 0 },
			// the planted hashes start with a zero byte, so the short hash still finds the receipt
			"short tx hash": func(m *types.MsgPolygonStakeUpdate) { m.TxHash = m.TxHash[1:] },
			"no relayer":    func(m *types.MsgPolygonStakeUpdate) { m.From = "" },
		} {
			msg := env.stakeUpdate(1, 2, pol(55), pol(30))
			mutate(msg)
			req.Equal(no, env.vote(msg), name)
		}

		// the event's own nonce is not the message's
		msg := env.stakeUpdate(1, 7, pol(55), pol(30))
		msg.Nonce = 2
		req.Equal(no, env.vote(msg))
	})

	s.Run("bor block and receipt", func() {
		msg := env.stakeUpdate(1, 2, pol(55), pol(30))
		hash := common.BytesToHash(msg.TxHash)

		env.finalized = msg.BlockNumber - 1
		req.Equal(no, env.vote(msg), "block not yet finalized by a milestone")
		env.finalized = msg.BlockNumber
		req.Equal(yes, env.vote(msg), "the milestone's last block is final")
		env.finalized = 0
		req.Equal(no, env.vote(msg), "no milestone yet")
		env.finalized = 1000

		receipt := *env.bor.receipts[hash]
		for name, broken := range map[string]func(r *ethTypes.Receipt){
			"failed transaction":      func(r *ethTypes.Receipt) { r.Status = ethTypes.ReceiptStatusFailed },
			"no block number":         func(r *ethTypes.Receipt) { r.BlockNumber = nil },
			"other block":             func(r *ethTypes.Receipt) { r.BlockNumber = big.NewInt(1) },
			"not the canonical block": func(r *ethTypes.Receipt) { r.BlockHash = common.Hash{1} },
			"nil log":                 func(r *ethTypes.Receipt) { r.Logs = append([]*ethTypes.Log{nil}, r.Logs...) },
			"log of another contract": func(r *ethTypes.Receipt) {
				l := *r.Logs[0]
				l.Address = common.Address{7}
				r.Logs = []*ethTypes.Log{&l}
			},
			"no logs": func(r *ethTypes.Receipt) { r.Logs = nil },
		} {
			mutated := receipt
			broken(&mutated)
			env.bor.receipts[hash] = &mutated
			req.Equal(no, env.vote(msg), name)
		}
		env.bor.receipts[hash] = &receipt

		delete(env.bor.headers, msg.BlockNumber)
		req.Equal(no, env.vote(msg), "bor does not have the block")

		env.bor.receiptErr = errors.New("bor is down")
		req.Equal(no, env.vote(env.stakeUpdate(1, 2, pol(55), pol(30))))
		env.bor.receiptErr = nil
		req.Equal(no, env.vote(types.NewMsgPolygonStakeUpdate(polygonRelayer, 1, pol(55), pol(30), common.Hash{8}.Bytes(), 1, 600, 2)), "no such transaction")
	})

	s.Run("fork and contract", func() {
		msg := env.stakeUpdate(1, 2, pol(55), pol(30))
		req.Equal(no, s.sideHandler(s.ctx.WithBlockHeight(polygonForkHeight-1), msg), "before the fork")

		helper.SetPolygonStakingAddress("")
		req.Equal(no, env.vote(msg), "no staking contract configured")
		helper.SetPolygonStakingAddress(common.Address{5}.Hex())
		req.Equal(no, env.vote(msg), "event of a contract that is not the configured one")
		helper.SetPolygonStakingAddress(env.contract.Hex())
		req.Equal(yes, env.vote(msg))

		req.NoError(env.apply(msg))
		req.Equal(no, env.vote(msg), "an event is processed once")
	})

	s.Run("registration", func() {
		pubKey, other := newPubKey(), newPubKey()
		req.Equal(yes, env.vote(env.register(1_000_000, 1, pubKey)))

		wrongKey := env.register(1_000_001, 1, pubKey)
		wrongKey.SignerPubKey = other
		req.Equal(no, env.vote(wrongKey), "public key is not the event's")

		// an event whose signer address does not belong to its public key
		txHash, block, logIndex := env.plant(helper.ValidatorRegisteredEvent, []common.Hash{idTopic(1_000_002), signerTopic(other)}, big.NewInt(1), pubKey[1:])
		req.Equal(no, env.vote(types.NewMsgPolygonValidatorRegister(polygonRelayer, 1_000_002, pubKey, txHash, logIndex, block, 1)))

		compressed := env.register(1_000_003, 1, pubKey)
		compressed.SignerPubKey = pubKey[:33]
		req.Equal(no, env.vote(compressed), "public key must be uncompressed")
	})

	// the update applied above was validator 1's second Polygon event
	s.Run("signer change and exit", func() {
		oldKey, newKey := newPubKey(), newPubKey()
		req.Equal(yes, env.vote(env.signerUpdate(1, 3, oldKey, newKey)))
		swapped := env.signerUpdate(1, 3, oldKey, newKey)
		swapped.NewSignerPubKey = oldKey
		req.Equal(no, env.vote(swapped), "public key is not the event's new signer")

		req.Equal(yes, env.vote(env.exit(1, 3)))
		otherValidator := env.exit(1, 3)
		otherValidator.ValId = 2
		otherValidator.Nonce = 1
		req.Equal(no, env.vote(otherValidator))

		// a message that is not a Polygon staking message never passes these handlers
		server := stakeKeeper.NewSideMsgServerImpl(s.stakeKeeper)
		method := sdk.MsgTypeURL(&types.MsgPolygonValidatorExit{})
		req.Equal(no, server.SideTxHandler(method)(s.ctx.WithBlockHeight(polygonForkHeight), &types.MsgValidatorExit{}))
		req.Error(server.PostTxHandler(method)(s.ctx.WithBlockHeight(polygonForkHeight+1), &types.MsgValidatorExit{}, yes))

		// a message of one kind pointing at an event of another
		exitMsg := env.exit(1, 3)
		req.Equal(no, env.vote(types.NewMsgPolygonStakeUpdate(polygonRelayer, 1, pol(1), pol(10), exitMsg.TxHash, exitMsg.LogIndex, exitMsg.BlockNumber, 3)))
	})
}

func (s *KeeperTestSuite) TestPostHandlePolygonStakeUpdate() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	pol := tenthsOfPOL

	validator, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1)
	req.NoError(err)
	ethereumPower := validator.VotingPower
	power := func() int64 {
		v, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1)
		req.NoError(err)
		return v.VotingPower
	}

	first := env.stakeUpdate(1, 1, pol(26), math.ZeroInt())
	req.Error(s.sideMsgCfg.GetPostHandler(first)(s.ctx.WithBlockHeight(polygonForkHeight+1), first, sidetxs.Vote_VOTE_NO), "rejected side tx")
	req.Error(s.sideMsgCfg.GetPostHandler(first)(s.ctx.WithBlockHeight(polygonForkHeight), first, sidetxs.Vote_VOTE_YES), "voted on below the fork")
	req.Zero(env.stake(1).PolygonNonce)

	applyCtx := s.ctx.WithBlockHeight(polygonForkHeight + 1).WithEventManager(sdk.NewEventManager())
	req.NoError(s.sideMsgCfg.GetPostHandler(first)(applyCtx, first, sidetxs.Vote_VOTE_YES))
	events := applyCtx.EventManager().Events()
	req.Len(events, 1, "the bridge learns from this event that the relay was applied")
	req.Equal(types.EventTypePolygonStaking, events[0].Type)
	req.Equal(pol(26).String(), env.stake(1).PolygonStake.String())
	req.Equal(uint64(1), env.stake(1).PolygonNonce)
	req.Equal(ethereumPower+2, power(), "Polygon stake adds to the Ethereum stake")
	req.Error(env.apply(first), "an event is applied once")
	sameEvent := types.NewMsgPolygonStakeUpdate(polygonRelayer, 2, pol(26), math.ZeroInt(), first.TxHash, first.LogIndex, first.BlockNumber, 1)
	req.Error(env.apply(sameEvent), "not even as another validator's next event")
	req.Zero(env.stake(2).PolygonNonce)
	req.Error(env.apply(env.stakeUpdate(1, 3, pol(30), math.ZeroInt())), "events are applied in nonce order")

	// a landing is held until the Ethereum half of the migration has been read
	landing := env.stakeUpdate(1, 2, pol(66), pol(40))
	req.Error(env.apply(landing))
	req.Equal(uint64(1), env.stake(1).PolygonNonce, "a held update does not consume its nonce")
	req.Equal(ethereumPower+2, power())

	stake := env.stake(1)
	stake.Migrated = pol(40)
	req.NoError(s.stakeKeeper.SetValidatorStake(s.ctx, stake))
	req.NoError(env.apply(landing))
	req.Equal(ethereumPower+6, power(), "landed POL is counted as Polygon stake, no longer as in transit")

	req.Error(env.apply(env.stakeUpdate(1, 3, pol(66), pol(39))), "landed POL never goes down")

	// an emptied pool leaves the Ethereum stake
	req.NoError(env.apply(env.stakeUpdate(1, 3, math.ZeroInt(), pol(40))))
	req.Equal(ethereumPower, power())

	// a validator that exited on Ethereum keeps no power, whatever is staked with it on Polygon
	exited, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 2)
	req.NoError(err)
	exited.EndEpoch, exited.VotingPower = 1, 0
	req.NoError(s.stakeKeeper.AddValidator(s.ctx, exited))
	req.NoError(env.apply(env.stakeUpdate(2, 1, pol(500), math.ZeroInt())))
	exited, err = s.stakeKeeper.GetValidatorFromValID(s.ctx, 2)
	req.NoError(err)
	req.Zero(exited.VotingPower)
	req.Equal(pol(500).String(), env.stake(2).PolygonStake.String())

	// a pool of a validator Heimdall does not know is recorded and gives no one power
	req.NoError(env.apply(env.stakeUpdate(77, 1, pol(10), math.ZeroInt())))
	req.Equal(pol(10).String(), env.stake(77).PolygonStake.String())
}

func (s *KeeperTestSuite) TestPolygonRegistrationAndAdmission() {
	req := s.Require()
	env := s.setupPolygon()
	set := stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	req.NoError(s.stakeKeeper.UpdatePreviousBlockValidatorSetInStore(s.ctx, set))
	pol := tenthsOfPOL

	pending := env.pending
	inSet := func(valID uint64) bool {
		current, err := s.stakeKeeper.GetValidatorSet(s.ctx)
		req.NoError(err)
		for _, v := range current.Validators {
			if v.ValId == valID {
				return true
			}
		}
		return false
	}

	// registrations the staking contract must not be able to make
	req.NoError(env.apply(env.register(999_999, 1, newPubKey())))
	req.NoError(env.apply(env.register(1, 1, newPubKey())))
	req.Empty(pending(), "an ID below the Polygon range, or one in use, is not registered")
	req.Equal(uint64(1), env.stake(999_999).PolygonNonce, "its event is consumed all the same")
	req.Equal(types.Registration_REGISTRATION_ETHEREUM, env.stake(1).Registration)

	keyA, keyB, keyC := newPubKey(), newPubKey(), newPubKey()
	req.NoError(env.apply(env.register(1_000_001, 1, keyB)))
	req.NoError(env.apply(env.register(1_000_000, 1, keyA)))
	req.Equal([]uint64{1_000_000, 1_000_001}, pending())
	req.Equal(types.Registration_REGISTRATION_POLYGON, env.stake(1_000_000).Registration)

	env.endBlock()
	req.False(inSet(1_000_000), "a validator with nothing staked yet is not admitted")

	req.NoError(env.apply(env.stakeUpdate(1_000_000, 2, pol(9), math.ZeroInt())))
	env.endBlock()
	req.False(inSet(1_000_000), "less than one POL is no voting power")

	// both have stake, and the set has one free slot
	oneSlot := types.DefaultParams()
	oneSlot.MaxValidators = 3
	req.NoError(s.stakeKeeper.SetNativeStakingParams(s.ctx, oneSlot))
	req.NoError(env.apply(env.stakeUpdate(1_000_001, 2, pol(70), math.ZeroInt())))
	req.NoError(env.apply(env.stakeUpdate(1_000_000, 3, pol(50), math.ZeroInt())))
	env.endBlock()
	req.True(inSet(1_000_000), "the lowest pending ID takes the free slot")
	req.False(inSet(1_000_001))
	req.Equal([]uint64{1_000_001}, pending())

	admitted, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1_000_000)
	req.NoError(err)
	req.Equal(int64(5), admitted.VotingPower)
	req.Equal(types.SignerAddress(keyA), admitted.Signer)
	req.Equal(keyA, admitted.PubKey)
	req.Equal(uint64(2), admitted.StartEpoch, "admission takes effect in the current epoch")
	records := s.statusRecords()
	req.Equal(types.ValidatorStatus{ValidatorId: 1_000_000, InSet: true}, records[len(records)-1].Validators[0])

	// a later stake update moves an admitted validator's power
	req.NoError(env.apply(env.stakeUpdate(1_000_000, 4, pol(80), math.ZeroInt())))
	admitted, err = s.stakeKeeper.GetValidatorFromValID(s.ctx, 1_000_000)
	req.NoError(err)
	req.Equal(int64(8), admitted.VotingPower)

	// with two free slots, a pending validator that cannot be admitted does not use one up
	twoSlots := types.DefaultParams()
	twoSlots.MaxValidators = 5
	req.NoError(s.stakeKeeper.SetNativeStakingParams(s.ctx, twoSlots))
	req.NoError(env.apply(env.register(1_000_005, 1, newPubKey())))
	req.NoError(env.apply(env.register(1_000_004, 1, newPubKey())))
	req.NoError(env.apply(env.stakeUpdate(1_000_005, 2, pol(30), math.ZeroInt())))
	env.endBlock()
	req.True(inSet(1_000_001))
	req.True(inSet(1_000_005), "1000004 has no stake yet and is passed over")
	req.Equal([]uint64{1_000_004}, pending())
	req.NoError(env.apply(env.exit(1_000_004, 2)))

	// with room again, a pending validator whose key is in use still waits
	req.NoError(s.stakeKeeper.SetNativeStakingParams(s.ctx, types.DefaultParams()))
	req.NoError(env.apply(env.register(1_000_002, 1, keyA)))
	req.NoError(env.apply(env.stakeUpdate(1_000_002, 2, pol(20), math.ZeroInt())))
	env.endBlock()
	req.False(inSet(1_000_002), "its signer key belongs to validator 1000000")

	// it changes to a free key and is admitted
	req.NoError(env.apply(env.signerUpdate(1_000_002, 3, keyA, keyC)))
	env.endBlock()
	req.True(inSet(1_000_002))
	req.Empty(pending())
}

func (s *KeeperTestSuite) TestPolygonSignerChangeAndExit() {
	req := s.Require()
	env := s.setupPolygon()
	set := stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	req.NoError(s.stakeKeeper.UpdatePreviousBlockValidatorSetInStore(s.ctx, set))
	pol := tenthsOfPOL

	keyA, keyB, keyC := newPubKey(), newPubKey(), newPubKey()
	req.NoError(env.apply(env.register(1_000_000, 1, keyA)))
	req.NoError(env.apply(env.stakeUpdate(1_000_000, 2, pol(50), math.ZeroInt())))
	env.endBlock()
	signer := func() string {
		v, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1_000_000)
		req.NoError(err)
		return v.Signer
	}
	req.Equal(types.SignerAddress(keyA), signer())

	// a signer change of a validator in the set is held, not applied
	req.NoError(env.apply(env.signerUpdate(1_000_000, 3, keyA, keyB)))
	req.Equal(types.SignerAddress(keyA), signer())
	req.Equal(keyB, env.stake(1_000_000).PendingSignerPubKey)
	req.Equal(uint64(3), env.stake(1_000_000).PendingSignerNonce)

	// a change to a key in use is consumed without effect; a later one replaces the held change
	ethereumValidator, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1)
	req.NoError(err)
	req.NoError(env.apply(env.signerUpdate(1_000_000, 4, keyA, ethereumValidator.PubKey)))
	req.Equal(keyB, env.stake(1_000_000).PendingSignerPubKey)
	req.Equal(uint64(4), env.stake(1_000_000).PolygonNonce)
	req.NoError(env.apply(env.signerUpdate(1_000_000, 5, keyA, keyC)))
	req.Equal(keyC, env.stake(1_000_000).PendingSignerPubKey)
	req.Equal(uint64(5), env.stake(1_000_000).PendingSignerNonce)

	// an exit of a validator in the set is held too, and it keeps its power meanwhile
	req.NoError(env.apply(env.exit(1_000_000, 6)))
	stake := env.stake(1_000_000)
	req.Equal(uint64(6), stake.PendingExitNonce)
	req.False(stake.Exited)
	req.True(stake.Exiting())
	validator, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, 1_000_000)
	req.NoError(err)
	req.Equal(int64(5), validator.VotingPower)

	// once exiting, a second exit and a signer change are consumed without effect
	req.NoError(env.apply(env.exit(1_000_000, 7)))
	req.NoError(env.apply(env.signerUpdate(1_000_000, 8, keyA, newPubKey())))
	stake = env.stake(1_000_000)
	req.Equal(uint64(6), stake.PendingExitNonce)
	req.Equal(keyC, stake.PendingSignerPubKey)
	req.Equal(uint64(8), stake.PolygonNonce)

	// a validator still waiting for admission leaves at once
	req.NoError(env.apply(env.register(1_000_001, 1, newPubKey())))
	req.NoError(env.apply(env.exit(1_000_001, 2)))
	req.True(env.stake(1_000_001).Exited)
	req.Empty(env.pending())
	req.NoError(env.apply(env.stakeUpdate(1_000_001, 3, pol(90), math.ZeroInt())))
	env.endBlock()
	_, err = s.stakeKeeper.GetValidatorFromValID(s.ctx, 1_000_001)
	req.Error(err, "an exited validator is never admitted")

	// the staking contract has no say over a validator registered on Ethereum
	req.NoError(env.apply(env.exit(1, 1)))
	req.NoError(env.apply(env.signerUpdate(1, 2, ethereumValidator.PubKey, newPubKey())))
	stake = env.stake(1)
	req.False(stake.Exiting())
	req.Empty(stake.PendingSignerPubKey)
	req.Equal(uint64(2), stake.PolygonNonce)
}

func (s *KeeperTestSuite) TestPolygonStakingMsgServerAndGenesis() {
	req := s.Require()
	env := s.setupPolygon()
	s.seedDivergedStore()

	atFork, beforeFork := s.ctx.WithBlockHeight(polygonForkHeight), s.ctx.WithBlockHeight(polygonForkHeight-1)
	register := env.register(1_000_000, 1, newPubKey())
	update := env.stakeUpdate(1, 1, tenthsOfPOL(10), math.ZeroInt())
	signerUpdate := env.signerUpdate(1_000_000, 2, register.SignerPubKey, newPubKey())
	exit := env.exit(1_000_000, 2)

	// before the fork every one of them fails, which keeps them out of a block
	_, err := s.msgServer.PolygonValidatorRegister(beforeFork, register)
	req.Error(err)
	_, err = s.msgServer.PolygonStakeUpdate(beforeFork, update)
	req.Error(err)
	_, err = s.msgServer.PolygonSignerUpdate(beforeFork, signerUpdate)
	req.Error(err)
	_, err = s.msgServer.PolygonValidatorExit(beforeFork, exit)
	req.Error(err)

	_, err = s.msgServer.PolygonValidatorRegister(atFork, register)
	req.NoError(err)
	_, err = s.msgServer.PolygonStakeUpdate(atFork, update)
	req.NoError(err)
	req.NoError(env.apply(register))
	req.NoError(env.apply(update))
	_, err = s.msgServer.PolygonSignerUpdate(atFork, signerUpdate)
	req.NoError(err)
	_, err = s.msgServer.PolygonValidatorExit(atFork, exit)
	req.NoError(err)
	_, err = s.msgServer.PolygonStakeUpdate(atFork, update)
	req.Error(err, "an applied event is refused")

	env.endBlock()
	exported := s.stakeKeeper.ExportGenesis(s.ctx)
	req.NoError(exported.Validate())
	req.Equal([]types.PendingValidator{{ValId: 1_000_000, PubKey: register.SignerPubKey}}, exported.PendingValidators)
	req.ElementsMatch([]string{
		types.PolygonSequence(register.BlockNumber, register.LogIndex),
		types.PolygonSequence(update.BlockNumber, update.LogIndex),
	}, exported.PolygonSequences)

	s.SetupTest()
	s.stakeKeeper.InitGenesis(s.ctx, exported)
	reimported := s.stakeKeeper.ExportGenesis(s.ctx)
	req.Equal(exported.PendingValidators, reimported.PendingValidators)
	req.Equal(exported.PolygonSequences, reimported.PolygonSequences)
	req.Equal(uint64(1), reimported.ValidatorStakes[0].PolygonNonce)
}

// With no validator waiting for admission, the end of a block reads nothing for it: the ack count
// is read once, by the validator set update.
func (s *KeeperTestSuite) TestEndBlockerWithoutPendingValidators() {
	req := s.Require()
	helper.SetNativeStakingHeight(polygonForkHeight)
	defer helper.SetNativeStakingHeight(0)

	set := stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	req.NoError(s.stakeKeeper.UpdatePreviousBlockValidatorSetInStore(s.ctx, set))
	s.checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).Times(1).Return(uint64(1), nil)

	_, err := s.stakeKeeper.EndBlocker(s.ctx.WithBlockHeight(polygonForkHeight + 1))
	req.NoError(err)
}
