package keeper_test

import (
	"math/big"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

// ethereumTx is one Ethereum transaction in the fake: its logs are added in the order given.
type ethereumTx struct {
	env   *polygonEnv
	hash  common.Hash
	block uint64
	logs  []*ethTypes.Log
}

// ethereumTx starts a transaction in an Ethereum block of its own.
func (e *polygonEnv) ethereumTx() *ethereumTx {
	e.events++
	tx := &ethereumTx{env: e, hash: common.BigToHash(new(big.Int).SetUint64(0xe7e000 + e.events)), block: 700 + e.events}
	e.bor.ethereumReceipts[tx.hash] = &ethTypes.Receipt{Status: ethTypes.ReceiptStatusSuccessful, BlockNumber: new(big.Int).SetUint64(tx.block)}
	return tx
}

func (tx *ethereumTx) add(log *ethTypes.Log) uint64 {
	log.Index = uint(10 + len(tx.logs))
	tx.logs = append(tx.logs, log)
	tx.env.bor.ethereumReceipts[tx.hash].Logs = tx.logs
	return uint64(log.Index)
}

// stakeUpdate adds the StakeUpdate that StakingInfo logs with a validator's new Ethereum total.
func (tx *ethereumTx) stakeUpdate(valID, nonce uint64, newAmount math.Int) uint64 {
	params, err := tx.env.s.cmKeeper.GetParams(tx.env.s.ctx)
	tx.env.s.Require().NoError(err)

	return tx.add(&ethTypes.Log{
		Address: common.HexToAddress(params.ChainParams.StakingInfoAddress),
		Topics: []common.Hash{
			tx.env.bor.decoder.StakingInfoABI.Events[helper.StakeUpdateEvent].ID,
			idTopic(valID), idTopic(nonce), common.BigToHash(newAmount.BigInt()),
		},
	})
}

// migrated adds a StakeMigrated or ValidatorMigrated logged by contract.
func (tx *ethereumTx) migrated(contract common.Address, validatorMigration bool, valID, nonce uint64, amount math.Int) uint64 {
	name := helper.StakeMigratedEvent
	if validatorMigration {
		name = helper.ValidatorMigratedEvent
	}
	event := tx.env.bor.decoder.EventsHubABI.Events[name]
	data, err := event.Inputs.NonIndexed().Pack(amount.BigInt(), big.NewInt(99))
	tx.env.s.Require().NoError(err)

	return tx.add(&ethTypes.Log{
		Address: contract,
		Topics:  []common.Hash{event.ID, idTopic(valID), idTopic(nonce), common.BytesToHash(common.Address{0xd}.Bytes())},
		Data:    data,
	})
}

// migration plants a well-formed migration and returns the message that relays it.
func (e *polygonEnv) migration(validatorMigration bool, valID, nonce uint64, newAmount, amount math.Int) *types.MsgStakeMigration {
	tx := e.ethereumTx()
	updateIndex := tx.stakeUpdate(valID, nonce, newAmount)
	migrationIndex := tx.migrated(eventsHub, validatorMigration, valID, nonce, amount)

	return types.NewMsgStakeMigration(polygonRelayer, valID, newAmount, amount, validatorMigration, tx.hash.Bytes(), updateIndex, migrationIndex, tx.block, nonce)
}

func (s *KeeperTestSuite) TestSideHandleMsgStakeMigration() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	yes, no := sidetxs.Vote_VOTE_YES, sidetxs.Vote_VOTE_NO
	pol := tenthsOfPOL

	req.Equal(yes, env.vote(env.migration(false, 1, 1, pol(40), pol(60))), "a delegator's migration")
	req.Equal(yes, env.vote(env.migration(true, 1, 1, pol(40), pol(60))), "a validator's migration")
	req.Equal(yes, env.vote(env.migration(true, 1, 1, math.ZeroInt(), pol(100))), "the last Ethereum stake leaving")

	for name, mutate := range map[string]func(*types.MsgStakeMigration){
		"new amount":            func(m *types.MsgStakeMigration) { m.NewAmount = pol(41) },
		"migrated amount":       func(m *types.MsgStakeMigration) { m.MigratedAmount = pol(61) },
		"kind":                  func(m *types.MsgStakeMigration) { m.ValidatorMigration = true },
		"nonce":                 func(m *types.MsgStakeMigration) { m.Nonce = 2 },
		"validator":             func(m *types.MsgStakeMigration) { m.ValId = 2 },
		"unknown validator":     func(m *types.MsgStakeMigration) { m.ValId = 99 },
		"stake update index":    func(m *types.MsgStakeMigration) { m.LogIndex = 55 },
		"migration event index": func(m *types.MsgStakeMigration) { m.MigrationLogIndex = 55 },
		"other transaction":     func(m *types.MsgStakeMigration) { m.TxHash = common.Hash{3}.Bytes() },
		"other block":           func(m *types.MsgStakeMigration) { m.BlockNumber++ },
	} {
		msg := env.migration(false, 1, 1, pol(40), pol(60))
		mutate(msg)
		req.Equal(no, env.vote(msg), name)
	}

	s.Run("receipts that are not one migration", func() {
		relay := func(tx *ethereumTx, updateIndex, migrationIndex uint64) *types.MsgStakeMigration {
			return types.NewMsgStakeMigration(polygonRelayer, 1, pol(40), pol(60), false, tx.hash.Bytes(), updateIndex, migrationIndex, tx.block, 1)
		}

		plain := env.ethereumTx()
		req.Equal(no, env.vote(relay(plain, plain.stakeUpdate(1, 1, pol(40)), 11)), "a stake update with no migration event")

		twice := env.ethereumTx()
		update := twice.stakeUpdate(1, 1, pol(40))
		first := twice.migrated(eventsHub, false, 1, 1, pol(60))
		twice.migrated(eventsHub, true, 1, 1, pol(60))
		req.Equal(no, env.vote(relay(twice, update, first)), "two migration events for one stake update")

		other := env.ethereumTx()
		update = other.stakeUpdate(1, 1, pol(40))
		req.Equal(no, env.vote(relay(other, update, other.migrated(eventsHub, false, 2, 1, pol(60)))), "another validator's migration")
		otherNonce := env.ethereumTx()
		update = otherNonce.stakeUpdate(1, 1, pol(40))
		req.Equal(no, env.vote(relay(otherNonce, update, otherNonce.migrated(eventsHub, false, 1, 2, pol(60)))), "a migration with another nonce")

		forged := env.ethereumTx()
		update = forged.stakeUpdate(1, 1, pol(40))
		req.Equal(no, env.vote(relay(forged, update, forged.migrated(common.Address{0xba}, false, 1, 1, pol(60)))), "an event of a contract that is not EventsHub")

		// two validators' migrations in one transaction are each one migration
		both := env.ethereumTx()
		update = both.stakeUpdate(1, 1, pol(40))
		migrationIndex := both.migrated(eventsHub, false, 1, 1, pol(60))
		both.stakeUpdate(2, 1, pol(40))
		both.migrated(eventsHub, false, 2, 1, pol(60))
		req.Equal(yes, env.vote(relay(both, update, migrationIndex)))
	})

	s.Run("fork and EventsHub", func() {
		msg := env.migration(false, 1, 1, pol(40), pol(60))
		req.Equal(no, s.sideHandler(s.ctx.WithBlockHeight(polygonForkHeight-1), msg), "before the fork")

		helper.SetEventsHubAddress("")
		req.Equal(no, env.vote(msg), "no EventsHub configured")
		helper.SetEventsHubAddress(eventsHub.Hex())

		req.NoError(env.apply(msg))
		req.Equal(no, env.vote(msg), "a migration is processed once")
	})

	server := s.sideMsgCfg.GetSideHandler(&types.MsgStakeMigration{})
	req.Equal(no, server(s.ctx.WithBlockHeight(polygonForkHeight), &types.MsgStakeUpdate{}), "another message type")
}

// A stake update with a migration event beside it must not be applied as a plain stake update:
// the POL would drop out of the voting power as if it had been unbonded.
func (s *KeeperTestSuite) TestSideHandleMsgStakeUpdateRefusesMigrations() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	yes, no := sidetxs.Vote_VOTE_YES, sidetxs.Vote_VOTE_NO
	pol := tenthsOfPOL

	plainUpdate := func(tx *ethereumTx, index uint64, amount math.Int) *types.MsgStakeUpdate {
		msg, err := types.NewMsgStakeUpdate(polygonRelayer, 1, amount, tx.hash.Bytes(), index, tx.block, 1)
		req.NoError(err)
		return msg
	}

	migrationTx := env.ethereumTx()
	index := migrationTx.stakeUpdate(1, 1, pol(40))
	migrationTx.migrated(eventsHub, false, 1, 1, pol(60))
	asUnbond := plainUpdate(migrationTx, index, pol(40))

	req.Equal(no, env.vote(asUnbond))
	req.Equal(yes, s.sideHandler(s.ctx.WithBlockHeight(polygonForkHeight-1), asUnbond), "before the fork nothing can migrate")
	helper.SetEventsHubAddress("")
	req.Equal(yes, env.vote(asUnbond), "nor on a network with no EventsHub")
	helper.SetEventsHubAddress(eventsHub.Hex())

	// a plain stake update, with another validator's migration in the same transaction
	unbondTx := env.ethereumTx()
	index = unbondTx.stakeUpdate(1, 1, pol(40))
	unbondTx.migrated(eventsHub, false, 2, 1, pol(60))
	req.Equal(yes, env.vote(plainUpdate(unbondTx, index, pol(40))))

	// only EventsHub's logs are decoded as migrations
	decodes := env.bor.migrationDecodes
	plainTx := env.ethereumTx()
	req.Equal(yes, env.vote(plainUpdate(plainTx, plainTx.stakeUpdate(1, 1, pol(40)), pol(40))))
	req.Equal(decodes, env.bor.migrationDecodes)

	// from the fork a validator's Ethereum stake can be below one POL, down to nothing
	for _, amount := range []int64{5, 0} {
		tx := env.ethereumTx()
		msg := plainUpdate(tx, tx.stakeUpdate(1, 1, pol(amount)), pol(amount))
		req.Equal(yes, env.vote(msg), "%d tenths of a POL after the fork", amount)
		req.Equal(no, s.sideHandler(s.ctx.WithBlockHeight(polygonForkHeight-1), msg), "%d tenths of a POL before the fork", amount)
	}
	tooMuch := types.MaxValidatorStake.AddRaw(1)
	tx := env.ethereumTx()
	req.Equal(no, env.vote(plainUpdate(tx, tx.stakeUpdate(1, 1, tooMuch), tooMuch)))
	tx = env.ethereumTx()
	req.Equal(yes, env.vote(plainUpdate(tx, tx.stakeUpdate(1, 1, types.MaxValidatorStake), types.MaxValidatorStake)))
}

func (s *KeeperTestSuite) TestPostHandleMsgStakeMigration() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	pol := tenthsOfPOL

	validator := func(valID uint64) types.Validator {
		v, err := s.stakeKeeper.GetValidatorFromValID(s.ctx, valID)
		req.NoError(err)
		return v
	}
	power := validator(1).VotingPower
	ethereum := math.NewInt(power).Mul(math.NewIntWithDecimal(1, 18))

	// 6 POL of validator 1's stake migrates
	msg := env.migration(false, 1, 1, ethereum.Sub(pol(60)), pol(60))
	handler := s.sideMsgCfg.GetPostHandler(msg)
	req.Error(handler(s.ctx.WithBlockHeight(polygonForkHeight+1), msg, sidetxs.Vote_VOTE_NO), "rejected side tx")
	req.Error(handler(s.ctx.WithBlockHeight(polygonForkHeight), msg, sidetxs.Vote_VOTE_YES), "voted on below the fork")
	req.Error(handler(s.ctx.WithBlockHeight(polygonForkHeight+1), &types.MsgStakeUpdate{}, sidetxs.Vote_VOTE_YES), "another message type")
	req.Zero(validator(1).Nonce)

	applyCtx := s.ctx.WithBlockHeight(polygonForkHeight + 1).WithEventManager(sdk.NewEventManager())
	req.NoError(handler(applyCtx, msg, sidetxs.Vote_VOTE_YES))
	req.Equal(types.EventTypeStakeMigration, applyCtx.EventManager().Events()[0].Type)

	stake := env.stake(1)
	req.Equal(ethereum.Sub(pol(60)).String(), stake.EthereumStake.String())
	req.Equal(pol(60).String(), stake.Migrated.String())
	req.Equal(pol(60).String(), stake.InTransit().String())
	req.Equal(types.Registration_REGISTRATION_ETHEREUM, stake.Registration, "a delegator's migration leaves the validator on Ethereum")
	req.Equal(power, validator(1).VotingPower, "a migration never changes voting power")
	req.Equal(uint64(1), validator(1).Nonce)

	req.Error(env.apply(msg), "a migration is applied once")
	req.Error(env.apply(env.migration(false, 1, 3, pol(10), pol(10))), "Ethereum events are applied in nonce order")

	// the POL lands: the stake update that was held before the migration was read now applies
	req.NoError(env.apply(env.stakeUpdate(1, 1, pol(60), pol(60))))
	req.True(env.stake(1).InTransit().IsZero())
	req.Equal(power, validator(1).VotingPower)

	// the validator migrates its own stake: its record of migrated POL grows, and it is now a
	// validator whose key changes and exits happen on Polygon
	req.NoError(env.apply(env.migration(true, 1, 2, math.ZeroInt(), ethereum.Sub(pol(60)))))
	stake = env.stake(1)
	req.True(stake.EthereumStake.IsZero())
	req.Equal(ethereum.String(), stake.Migrated.String(), "the record of migrated POL only grows")
	req.Equal(types.Registration_REGISTRATION_MIGRATED, stake.Registration)
	req.Equal(power, validator(1).VotingPower)
	req.NoError(env.apply(env.exit(1, 2)))
	req.Equal(uint64(2), env.stake(1).PendingExitNonce, "its exit on Polygon is now taken, and held")

	// a validator that exited on Ethereum keeps no power while its delegators migrate
	exited := validator(2)
	exited.EndEpoch, exited.VotingPower = 1, 0
	req.NoError(s.stakeKeeper.AddValidator(s.ctx, exited))
	req.NoError(env.apply(env.migration(false, 2, 1, pol(5), pol(20))))
	req.Zero(validator(2).VotingPower)
	req.Equal(pol(20).String(), env.stake(2).Migrated.String())
}

func (s *KeeperTestSuite) TestStakeMigrationMsgServer() {
	req := s.Require()
	env := s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	atFork, beforeFork := s.ctx.WithBlockHeight(polygonForkHeight), s.ctx.WithBlockHeight(polygonForkHeight-1)

	msg := env.migration(false, 1, 1, tenthsOfPOL(40), tenthsOfPOL(60))
	_, err := s.msgServer.StakeMigration(beforeFork, msg)
	req.Error(err, "before the fork the message fails, which keeps it out of a block")
	_, err = s.msgServer.StakeMigration(atFork, msg)
	req.NoError(err)

	noRelayer := env.migration(false, 1, 1, tenthsOfPOL(40), tenthsOfPOL(60))
	noRelayer.From = ""
	_, err = s.msgServer.StakeMigration(atFork, noRelayer)
	req.ErrorIs(err, types.ErrInvalidMsg)

	unknown := env.migration(false, 99, 1, tenthsOfPOL(40), tenthsOfPOL(60))
	_, err = s.msgServer.StakeMigration(atFork, unknown)
	req.ErrorIs(err, types.ErrNoValidator)

	req.NoError(env.apply(msg))
	_, err = s.msgServer.StakeMigration(atFork, msg)
	req.Error(err, "an applied migration is refused")

}

// A stake update below one POL passes the message server only from the native staking fork, and
// one above the maximum never does.
func (s *KeeperTestSuite) TestStakeUpdateMsgServerAmounts() {
	req := s.Require()
	s.setupPolygon()
	stakeSim.LoadRandomValidatorSet(req, 2, s.stakeKeeper, s.ctx, false, 0, 0)
	atFork, beforeFork := s.ctx.WithBlockHeight(polygonForkHeight), s.ctx.WithBlockHeight(polygonForkHeight-1)

	update := func(amount math.Int) *types.MsgStakeUpdate {
		msg, err := types.NewMsgStakeUpdate(polygonRelayer, 2, amount, common.Hash{4}.Bytes(), 1, 800, 1)
		req.NoError(err)
		req.NoError(msg.ValidateBasic())
		return msg
	}

	for _, amount := range []math.Int{math.ZeroInt(), tenthsOfPOL(5)} {
		_, err := s.msgServer.StakeUpdate(beforeFork, update(amount))
		req.ErrorIs(err, types.ErrInvalidMsg)
		_, err = s.msgServer.StakeUpdate(atFork, update(amount))
		req.NoError(err)
	}

	_, err := s.msgServer.StakeUpdate(atFork, update(types.MaxValidatorStake))
	req.NoError(err)
	_, err = s.msgServer.StakeUpdate(atFork, update(types.MaxValidatorStake.AddRaw(1)))
	req.ErrorIs(err, types.ErrInvalidMsg)
}
