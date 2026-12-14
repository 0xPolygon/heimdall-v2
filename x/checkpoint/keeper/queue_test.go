package keeper_test

import (
	"errors"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/mock"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/metrics"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	hmTypes "github.com/0xPolygon/heimdall-v2/types"
	cmTypes "github.com/0xPolygon/heimdall-v2/x/chainmanager/types"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/testutil"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const maxWaiting = types.MaxSignedCheckpoints

func signaturesOf(signers ...byte) types.CheckpointSignatures {
	var signatures types.CheckpointSignatures
	for _, signer := range signers {
		signatures.Signatures = append(signatures.Signatures, types.CheckpointSignature{
			ValidatorAddress: common.BytesToAddress([]byte{signer}).Bytes(),
			Signature:        []byte{signer, signer},
		})
	}

	return signatures
}

// postForkHeight is a height after stakingForkHeight where checkpoints are signed ahead.
const postForkHeight = 100

// signAhead brings the keeper to where Ethereum has accepted a checkpoint signed since the fork,
// and returns that checkpoint. From there checkpoints are signed ahead of it.
func (e *stakingEnv) signAhead() types.Checkpoint {
	req := e.s.Require()
	first := testutil.GenRandCheckpoint(0, 256, 1)
	e.lists[9] = stakeListWith(1)

	req.NoError(e.sign(first, 10))
	// checkpoints are signed ahead only from the fork
	e.s.ctx = e.s.ctx.WithBlockHeight(stakingForkHeight - 1)
	req.NoError(e.s.checkpointKeeper.FlushCheckpointBuffer(e.s.ctx))
	e.s.ctx = e.s.ctx.WithBlockHeight(postForkHeight)
	req.NoError(e.s.checkpointKeeper.SetCheckpointBuffer(e.s.ctx, first))
	req.NoError(e.ackAs(first, 1))
	req.Equal(1, e.rotations, "until Ethereum has accepted one, the proposer changes at the ack")
	e.rotations = 0

	return first
}

// ackWaiting acks a checkpoint with the number after the last accepted one, as Ethereum would.
func (e *stakingEnv) ackWaiting(checkpoint types.Checkpoint) error {
	last, err := e.s.checkpointKeeper.GetLastCheckpoint(e.s.ctx)
	e.s.Require().NoError(err)

	return e.ackAs(checkpoint, last.Id+1)
}

// nextCheckpoint returns a checkpoint that continues the given one.
func nextCheckpoint(previous types.Checkpoint) types.Checkpoint {
	return testutil.GenRandCheckpoint(previous.EndBlock+1, 256, previous.Id+1)
}

func (e *stakingEnv) buffered() types.Checkpoint {
	buffered, err := e.s.checkpointKeeper.GetCheckpointFromBuffer(e.s.ctx)
	e.s.Require().NoError(err)
	return buffered
}

func (s *KeeperTestSuite) TestCheckpointsSignedAhead() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	first := env.signAhead()
	listA, listB := stakeListWith(2), stakeListWith(3)
	env.lists[19], env.lists[29] = listA, listB

	// the first checkpoint after the ack is buffered, and the proposer changes as it is signed
	a := nextCheckpoint(first)
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, signaturesOf(1, 2)))
	req.NoError(env.sign(a, 20))
	req.Equal(1, env.rotations)
	req.Equal(a.RootHash, env.buffered().RootHash)
	_, err := keeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
	req.NoError(err)
	req.True(listA.Equal(*env.weighedWith), "Ethereum will weigh the next one with the list of the one before")

	// the next does not wait for Ethereum, and leaves the buffer to the one Ethereum is to accept
	b := nextCheckpoint(a)
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, signaturesOf(3)))
	req.NoError(env.sign(b, 30))
	req.Equal(2, env.rotations)
	req.Equal(a.RootHash, env.buffered().RootHash)
	_, err = keeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
	req.NoError(err)
	req.True(listB.Equal(*env.weighedWith))

	waiting := env.signedCheckpoints()
	req.Len(waiting, 2)
	req.Equal(a.RootHash, waiting[0].Checkpoint.RootHash, "oldest first")
	req.Equal(waiting[0].Checkpoint.Id+1, waiting[1].Checkpoint.Id)
	req.Equal(signaturesOf(1, 2).Signatures, waiting[0].Signatures, "each keeps its own signatures")
	req.Equal(signaturesOf(3).Signatures, waiting[1].Signatures)

	// none is replaced: a checkpoint must continue the last one signed
	req.Error(env.sign(nextCheckpoint(a), 31))
	req.Error(env.sign(nextCheckpoint(first), 31))
	req.Len(env.signedCheckpoints(), 2)

	// Ethereum accepts them in order, each as it was signed
	req.Error(env.ackWaiting(b))
	otherProposer := a
	otherProposer.Proposer = "0x00000000000000000000000000000000000000f1"
	req.ErrorContains(env.ackWaiting(otherProposer), "ack is not for checkpoint")
	req.Len(env.signedCheckpoints(), 2)
	req.Len(env.accepted, 1)

	ackTime := s.ctx.BlockTime().Add(time.Hour)
	s.ctx = s.ctx.WithBlockTime(ackTime)
	req.NoError(env.ackWaiting(a))
	req.Equal(2, env.rotations, "the proposer changed when the checkpoint was signed, not again at its ack")
	waiting = env.signedCheckpoints()
	req.Len(waiting, 1)
	req.Equal(b.RootHash, waiting[0].Checkpoint.RootHash)
	req.Equal(b.RootHash, env.buffered().RootHash, "the next in line moves into the buffer")
	req.Equal(uint64(ackTime.Unix()), env.buffered().Timestamp, "Ethereum's time to accept it starts at the ack")
	req.Equal(uint64(ackTime.Unix()), waiting[0].Checkpoint.Timestamp)
	accepted, err := keeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.True(listA.Equal(*accepted))

	req.NoError(env.ackWaiting(b))
	req.Empty(env.signedCheckpoints())
	req.Nil(env.buffered().RootHash, "nothing waits")

	// with nothing waiting, the next continues the last accepted one
	req.Error(env.sign(nextCheckpoint(a), 40))
	env.lists[39] = listB
	c := nextCheckpoint(b)
	req.NoError(env.sign(c, 40))
	req.Equal(c.RootHash, env.buffered().RootHash)
	req.Equal(3, env.rotations)
}

func (s *KeeperTestSuite) TestSigningAheadIsBounded() {
	req := s.Require()
	env := s.setupStaking()
	tip := env.signAhead()

	orig := helper.GetPurleyHeight()
	s.T().Cleanup(func() { helper.SetPurleyHeight(orig) })
	helper.SetPurleyHeight(1)
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(cmTypes.DefaultParams(), nil)

	chainParams := cmTypes.DefaultParams()
	s.topupKeeper.EXPECT().GetAllDividendAccounts(gomock.Any()).AnyTimes().Return([]hmTypes.DividendAccount{
		{User: "0x000000000000000000000000000000000000dEaD", FeeAmount: "1000"},
	}, nil)
	accountRoot := common.Hex2Bytes("b1c33eede53d5c39b5a2da9f1b5fe2bb49f7dbbbd98ac238b43294381eeb838a")
	s.contractCaller.Mock = mock.Mock{}
	s.contractCaller.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(true, nil)
	// proposal returns the message for a checkpoint that this node's Bor agrees with
	proposal := func(checkpoint types.Checkpoint) *types.MsgCheckpoint {
		s.contractCaller.On("GetRootHash", mock.Anything, checkpoint.StartBlock, checkpoint.EndBlock, mock.Anything).Return(checkpoint.RootHash, nil).Maybe()
		return types.NewMsgCheckpointBlock(env.proposer, checkpoint.StartBlock, checkpoint.EndBlock, checkpoint.RootHash, accountRoot, chainParams.ChainParams.BorChainId)
	}

	for i := range maxWaiting {
		// The Bor root cache is package-global, so keep these windows apart from other tests'.
		tip = testutil.GenRandCheckpoint(tip.EndBlock+1, 340+uint64(i), tip.Id+1)
		if i == 1 {
			// one waits in the buffer already: the next is voted for all the same
			req.Equal(sidetxs.Vote_VOTE_YES, s.sideHandler(s.ctx, proposal(tip)))
			_, err := s.msgServer.Checkpoint(s.ctx, proposal(tip))
			req.NoError(err)
			// before the fork nothing is signed ahead, and the occupied buffer is in the way
			beforeFork := s.ctx.WithBlockHeight(stakingForkHeight - 1)
			req.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(beforeFork, proposal(tip)))
			_, err = s.msgServer.Checkpoint(beforeFork, proposal(tip))
			req.ErrorIs(err, types.ErrNoAck)
		}
		req.NoError(env.sign(tip, 20+int64(i)), "checkpoint %d", i)
	}
	req.Len(env.signedCheckpoints(), maxWaiting)

	// with that many waiting for Ethereum, no more are proposed, voted for or signed
	blocked := proposal(testutil.GenRandCheckpoint(tip.EndBlock+1, 399, tip.Id+1))
	_, err := s.msgServer.Checkpoint(s.ctx.WithBlockHeight(postForkHeight), blocked)
	req.ErrorIs(err, types.ErrNoAck)
	req.ErrorContains(err, "wait for Ethereum")
	req.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(s.ctx.WithBlockHeight(postForkHeight), blocked))
	req.ErrorContains(env.sign(nextCheckpoint(tip), 100), "wait for Ethereum")
	req.Len(env.signedCheckpoints(), maxWaiting)

	// until Ethereum accepts the oldest
	req.NoError(env.ackWaiting(env.signedCheckpoints()[0].Checkpoint))
	req.NoError(env.sign(nextCheckpoint(tip), 100))
	req.Len(env.signedCheckpoints(), maxWaiting)
}

func (s *KeeperTestSuite) TestCheckpointSignedAgain() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	first := env.signAhead()
	chainParams := cmTypes.DefaultParams()
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(chainParams, nil)
	params, err := keeper.GetParams(s.ctx)
	req.NoError(err)

	signedAt := time.Unix(1_800_000_000, 0)
	expired := signedAt.Add(params.CheckpointBufferTime)
	s.ctx = s.ctx.WithBlockTime(signedAt)

	// The Bor root cache is package-global, so keep this window apart from other tests'.
	a := testutil.GenRandCheckpoint(first.EndBlock+1, 301, first.Id+1)
	b := nextCheckpoint(a)
	env.lists[19] = stakeListWith(2)
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, signaturesOf(5, 3, 1)))
	req.NoError(env.sign(a, 20))
	req.NoError(env.sign(b, 30))
	rotations := env.rotations
	head, second := env.signedCheckpoints()[0], env.signedCheckpoints()[1]

	s.contractCaller.Mock = mock.Mock{}
	s.contractCaller.On("CheckIfBlocksExist", mock.Anything, a.EndBlock+chainParams.BorChainTxConfirmations).Return(true, nil)
	noBor := s.contractCaller.On("GetRootHash", mock.Anything, a.StartBlock, a.EndBlock, params.MaxCheckpointLength).Return(nil, errors.New("bor unreachable"))

	resign := types.NewMsgCpResign(env.proposer, head.Checkpoint.Id)
	at := func(t time.Time) sdk.Context { return s.ctx.WithBlockHeight(60).WithBlockTime(t) }
	propose := func(ctx sdk.Context, msg *types.MsgCpResign) error {
		res, err := s.msgServer.CheckpointResign(ctx, msg)
		req.Equal(err == nil, res != nil)
		return err
	}
	vote := func(ctx sdk.Context, msg sdk.Msg) sidetxs.Vote { return s.sideMsgCfg.GetSideHandler(resign)(ctx, msg) }
	apply := func(ctx sdk.Context, msg sdk.Msg, result sidetxs.Vote) error {
		cached, write := ctx.CacheContext()
		err := s.sideMsgCfg.GetPostHandler(resign)(cached, msg, result)
		if err == nil {
			write()
		}
		return err
	}
	yes, no := sidetxs.Vote_VOTE_YES, sidetxs.Vote_VOTE_NO

	// what validators sign for it is what they signed before
	req.Equal(head.SignData, keeper.ResignBytes(s.ctx, resign))
	req.Nil(keeper.ResignBytes(s.ctx, types.NewMsgCpResign(env.proposer, second.Checkpoint.Id)), "only the oldest is signed again")
	req.Nil(keeper.ResignBytes(s.ctx, checkpointMsg(a)))

	// Ethereum still has time to accept it
	justBefore := at(expired.Add(-time.Second))
	req.ErrorContains(propose(justBefore, resign), "still has time")
	req.Equal(no, vote(justBefore, resign))
	req.ErrorContains(apply(justBefore, resign, yes), "still has time")

	// its time has passed. A validator whose Bor cannot give the root does not sign.
	late := at(expired)
	req.NoError(propose(late, resign))
	req.Equal(no, vote(late, resign))
	noBor.Unset()
	s.contractCaller.On("GetRootHash", mock.Anything, a.StartBlock, a.EndBlock, params.MaxCheckpointLength).Return(a.RootHash, nil)
	req.Equal(yes, vote(late, resign))

	// while it is overdue no new checkpoint is proposed or signed: validators sign one thing a block
	c := checkpointMsg(nextCheckpoint(b))
	_, err = s.msgServer.Checkpoint(late, c)
	req.ErrorIs(err, types.ErrNoAck)
	req.ErrorContains(err, "past its time")
	s.topupKeeper.EXPECT().GetAllDividendAccounts(gomock.Any()).Return(nil, errors.New("past the queue checks"))
	_, err = s.msgServer.Checkpoint(justBefore, c)
	req.ErrorContains(err, "dividends accounts")
	req.ErrorContains(s.sideMsgCfg.GetPostHandler(c)(late, c, yes), "past its time")

	notOldest := types.NewMsgCpResign(env.proposer, second.Checkpoint.Id)
	req.ErrorContains(propose(late, notOldest), "not the oldest")
	req.Equal(no, vote(late, notOldest))
	notProposer := types.NewMsgCpResign("0x00000000000000000000000000000000000000f1", head.Checkpoint.Id)
	req.ErrorIs(propose(late, notProposer), types.ErrInvalidMsg)
	req.Equal(no, vote(late, notProposer))
	req.Equal(no, vote(late, checkpointMsg(a)), "another message type")

	// the new signatures add to the old ones: validator 3 signed again, 2 and 4 are new
	again := signaturesOf(4, 3, 2)
	again.Signatures[1].Signature = []byte("new")
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, again))

	req.Error(apply(late, resign, no), "not approved")
	req.Error(apply(late, checkpointMsg(a), yes), "another message type")
	req.Equal(head.Signatures, env.signedCheckpoints()[0].Signatures)

	req.NoError(apply(late, resign, yes))
	resigned := env.signedCheckpoints()[0]
	want := signaturesOf(1, 2, 3, 4, 5).Signatures
	want[2].Signature = []byte("new")
	req.Equal(want, resigned.Signatures)
	req.Equal(head.SignData, resigned.SignData)
	req.Equal(uint64(expired.Unix()), resigned.Checkpoint.Timestamp, "Ethereum's time to accept it starts again")
	req.Equal(uint64(expired.Unix()), env.buffered().Timestamp)
	req.Equal(a.RootHash, env.buffered().RootHash)
	req.Equal(second.Signatures, env.signedCheckpoints()[1].Signatures)
	req.Equal(rotations, env.rotations)

	// so it cannot be signed again right away
	req.ErrorContains(propose(late, resign), "still has time")

	// an ack that arrives before the new signatures are applied wins
	muchLater := at(expired.Add(2 * params.CheckpointBufferTime))
	req.NoError(env.ackWaiting(a))
	req.ErrorContains(apply(muchLater, resign, yes), "not the oldest")
	req.Nil(keeper.ResignBytes(s.ctx, resign))
}

// A validator whose Bor has another root for the checkpoint's blocks does not sign it again.
func (s *KeeperTestSuite) TestCheckpointNotSignedAgainWithAnotherRoot() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	first := env.signAhead()
	chainParams := cmTypes.DefaultParams()
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(chainParams, nil)
	params, err := keeper.GetParams(s.ctx)
	req.NoError(err)

	// The Bor root cache is package-global, so keep this window apart from other tests'.
	a := testutil.GenRandCheckpoint(first.EndBlock+1, 311, first.Id+1)
	req.NoError(env.sign(a, 20))
	s.contractCaller.Mock = mock.Mock{}
	s.contractCaller.On("CheckIfBlocksExist", mock.Anything, a.EndBlock+chainParams.BorChainTxConfirmations).Return(true, nil)
	s.contractCaller.On("GetRootHash", mock.Anything, a.StartBlock, a.EndBlock, params.MaxCheckpointLength).Return(testutil.RandomBytes(), nil)

	resign := types.NewMsgCpResign(env.proposer, env.signedCheckpoints()[0].Checkpoint.Id)
	late := s.ctx.WithBlockHeight(60).WithBlockTime(s.ctx.BlockTime().Add(1000 * time.Hour))
	_, err = s.msgServer.CheckpointResign(late, resign)
	req.NoError(err)
	req.Equal(sidetxs.Vote_VOTE_NO, s.sideMsgCfg.GetSideHandler(resign)(late, resign))
}

// Before checkpoints are signed ahead, a signed checkpoint that is short of Ethereum's count is
// signed again right away, and again until its signers hold enough. What its list reflects takes
// effect only then: until then a validator that the list has leaving is still in the set, and its
// signature is the one that carries the checkpoint.
func (s *KeeperTestSuite) TestShortCheckpointSignedAgainBeforeSigningAhead() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(cmTypes.DefaultParams(), nil)
	params, err := keeper.GetParams(s.ctx)
	req.NoError(err)
	signedAt := time.Unix(1_800_000_000, 0)
	s.ctx = s.ctx.WithBlockHeight(postForkHeight).WithBlockTime(signedAt)

	// The Bor root cache is package-global, so keep this window apart from other tests'.
	first := testutil.GenRandCheckpoint(0, 321, 1)
	list := stakeListWith(3)
	env.lists[9] = list
	env.borHas(first)
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, signaturesOf(1)))
	req.NoError(env.signShort(first, 10))
	short := env.signedCheckpoints()[0]
	req.True(short.Short)
	req.Empty(env.signed)

	// validator 3 leaves by the list, and holds half of what Ethereum counts for this checkpoint
	env.weights = []stakeTypes.SignerWeight{signerWeight(1, 1), signerWeight(2, 1), signerWeight(3, 2)}
	resign := types.NewMsgCpResign(env.proposer, short.Checkpoint.Id)
	req.Equal(short.SignData, keeper.ResignBytes(s.ctx, resign))
	req.Nil(keeper.ResignBytes(s.ctx.WithBlockHeight(stakingForkHeight-1), resign), "nothing waits before the fork")
	req.ErrorContains(env.resign(s.ctx, short.Checkpoint.Id+1, 2), "not the oldest")

	// signed again with no wait: validator 2 adds too little
	later := s.ctx.WithBlockTime(signedAt.Add(time.Minute))
	req.NoError(env.resign(later, short.Checkpoint.Id, 2))
	again := env.signedCheckpoints()[0]
	req.True(again.Short)
	req.Equal(signaturesOf(1, 2).Signatures, again.Signatures)
	req.Equal(short.SignData, again.SignData)
	req.Nil(env.weighedWith, "Ethereum counts its ledger alone for the first checkpoint with a list")
	req.Empty(env.signed, "validator 3 is still in the set")
	req.Equal(uint64(later.BlockTime().Unix()), env.buffered().Timestamp)

	// a count that fails leaves it short, with the signatures it was given
	env.weightsErr = errors.New("unreadable stake")
	req.NoError(env.resign(later, short.Checkpoint.Id, 4))
	env.weightsErr = nil
	req.True(env.signedCheckpoints()[0].Short)
	req.Len(env.signedCheckpoints()[0].Signatures, 3)

	// validator 3 signs: the signers hold enough, and its exit takes effect
	req.NoError(env.resign(later, short.Checkpoint.Id, 3))
	cleared := env.signedCheckpoints()[0]
	req.False(cleared.Short)
	req.Equal(signaturesOf(1, 2, 3, 4).Signatures, cleared.Signatures)
	req.Len(env.signed, 1)
	req.True(list.Equal(env.signed[0]))
	req.Equal(0, env.rotations)

	// short no more, it is signed again only once Ethereum's time to accept it has passed
	req.ErrorContains(env.resign(later, short.Checkpoint.Id, 5), "still has time")
	overdue := later.WithBlockTime(later.BlockTime().Add(params.CheckpointBufferTime))
	req.NoError(env.resign(overdue, short.Checkpoint.Id, 5))
	req.Len(env.signedCheckpoints()[0].Signatures, 5)
	req.Len(env.signed, 1, "what the list reflects takes effect once")

	// the signatures cannot be stored, or what the list reflects applied
	s.store.failWrites = types.SignedCheckpointPrefixKey.Bytes()
	later2 := overdue.WithBlockTime(overdue.BlockTime().Add(params.CheckpointBufferTime))
	req.ErrorContains(env.resign(later2, short.Checkpoint.Id, 6), errStoreWrite.Error())
	s.store.failWrites = nil

	req.NoError(env.ack(first))
	req.Len(env.signed, 1)
	req.True(list.Equal(env.accepted[0]))
}

// Ethereum can accept a checkpoint that Heimdall counts as short, sent by anyone with the
// signatures. Heimdall kept it and signed no other, with the same blocks or with others, so the
// ack is for the one checkpoint it knows and its list is the one Ethereum holds.
func (s *KeeperTestSuite) TestShortCheckpointAcceptedBeforeSigningAhead() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	orig := helper.GetPurleyHeight()
	s.T().Cleanup(func() { helper.SetPurleyHeight(orig) })
	helper.SetPurleyHeight(1)
	s.ctx = s.ctx.WithBlockHeight(postForkHeight)

	first := testutil.GenRandCheckpoint(0, 256, 1)
	list := stakeListWith(1)
	env.lists[9], env.lists[19] = list, stakeListWith(2)
	req.NoError(env.signShort(first, 10))

	// the same blocks with a later list, and other blocks: neither is signed, now or once the
	// buffer has expired
	sameRange := first
	otherRange := testutil.GenRandCheckpoint(0, 300, 1)
	for _, ctx := range []sdk.Context{s.ctx, s.ctx.WithBlockTime(s.ctx.BlockTime().Add(1000 * time.Hour))} {
		for _, other := range []types.Checkpoint{sameRange, otherRange} {
			_, err := s.msgServer.Checkpoint(ctx, checkpointMsg(other))
			req.ErrorIs(err, types.ErrNoAck)
			req.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(ctx, checkpointMsg(other)))
			s.ctx = ctx
			req.ErrorContains(env.sign(other, 20), "not replaced")
		}
	}
	req.Len(env.signedCheckpoints(), 1)
	req.Empty(env.signed)

	req.Error(env.ack(otherRange), "Ethereum cannot hold a checkpoint that was not signed")
	req.NoError(env.ack(first))
	req.Empty(env.signedCheckpoints())
	req.Len(env.signed, 1, "what its list reflects takes effect at the ack")
	req.True(list.Equal(env.signed[0]))
	accepted, err := keeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.True(list.Equal(*accepted), "the list signed with it, not a later one")
}

// Signed ahead, the checkpoint that is short is the last one signed, behind others that wait. It
// is signed again where it stands, counted with the list of the one before it.
func (s *KeeperTestSuite) TestShortCheckpointSignedAgainBehindOthers() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	first := env.signAhead()
	s.cmKeeper.EXPECT().GetParams(gomock.Any()).AnyTimes().Return(cmTypes.DefaultParams(), nil)

	// The Bor root cache is package-global, so keep these windows apart from other tests'.
	a := testutil.GenRandCheckpoint(first.EndBlock+1, 322, first.Id+1)
	b := testutil.GenRandCheckpoint(a.EndBlock+1, 323, a.Id+1)
	listA, listB := stakeListWith(2), stakeListWith(3)
	env.lists[19], env.lists[29] = listA, listB
	env.borHas(a)
	env.borHas(b)
	req.NoError(env.sign(a, 20))
	req.NoError(keeper.SetCheckpointSignatures(s.ctx, signaturesOf(1)))
	req.NoError(env.signShort(b, 30))
	head, short := env.signedCheckpoints()[0], env.signedCheckpoints()[1]
	req.False(head.Short)
	req.True(short.Short)
	applied, buffered := len(env.signed), env.buffered()

	req.Equal(short.SignData, keeper.ResignBytes(s.ctx, types.NewMsgCpResign(env.proposer, short.Checkpoint.Id)))
	req.ErrorContains(env.resign(s.ctx, head.Checkpoint.Id, 2), "still has time", "the oldest is not short")

	env.weights = []stakeTypes.SignerWeight{signerWeight(1, 1), signerWeight(2, 3)}
	req.NoError(env.resign(s.ctx.WithBlockTime(s.ctx.BlockTime().Add(time.Minute)), short.Checkpoint.Id, 2))
	req.True(listA.Equal(*env.weighedWith), "Ethereum weighs it with the list of the checkpoint before it")
	cleared := env.signedCheckpoints()[1]
	req.False(cleared.Short)
	req.Equal(signaturesOf(1, 2).Signatures, cleared.Signatures)
	req.Equal(short.Checkpoint.Timestamp, cleared.Checkpoint.Timestamp)
	req.Equal(buffered, env.buffered(), "the buffer keeps the oldest, and its time")
	req.Equal(head, env.signedCheckpoints()[0])
	req.Len(env.signed, applied+1)
	req.True(listB.Equal(env.signed[applied]))

	// with none short, the next is signed
	env.lists[39] = listB
	req.NoError(env.sign(nextCheckpoint(b), 40))
	req.Len(env.signedCheckpoints(), 3)
	req.ErrorContains(env.resign(s.ctx, short.Checkpoint.Id, 3), "not the oldest")
}

// A store that cannot be read or written fails every step that depends on which checkpoints wait
// for Ethereum, rather than treating them as none.
func (s *KeeperTestSuite) TestSigningAheadStoreFailures() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	first := env.signAhead()
	a := nextCheckpoint(first)
	env.lists[19] = stakeListWith(2)
	req.NoError(env.sign(a, 20))
	b := nextCheckpoint(a)
	head := env.signedCheckpoints()[0]
	resign := types.NewMsgCpResign(env.proposer, head.Checkpoint.Id)
	late := s.ctx.WithBlockTime(s.ctx.BlockTime().Add(1000 * time.Hour))
	yes := sidetxs.Vote_VOTE_YES
	postResign := func() error { return s.sideMsgCfg.GetPostHandler(resign)(late, resign, yes) }

	for name, prefix := range map[string][]byte{
		"whether checkpoints are signed ahead": types.AcceptedStakeListPrefixKey.Bytes(),
		"the checkpoints that wait":            types.SignedCheckpointPrefixKey.Bytes(),
		"the params":                           types.ParamsPrefixKey.Bytes(),
	} {
		s.store.failReads = prefix

		_, err := s.msgServer.Checkpoint(s.ctx, checkpointMsg(b))
		req.Error(err, name)
		req.ErrorContains(env.sign(b, 30), errStoreRead.Error(), name)
		_, err = s.msgServer.CheckpointResign(late, resign)
		req.ErrorIs(err, types.ErrInvalidMsg, name)
		req.ErrorContains(err, errStoreRead.Error(), name)
		req.ErrorContains(postResign(), errStoreRead.Error(), name)

		if name != "the params" {
			enough, err := keeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
			req.ErrorIs(err, errStoreRead, name)
			req.False(enough, name)
			req.ErrorContains(env.ackWaiting(a), errStoreRead.Error(), name)
			req.Nil(keeper.ResignBytes(s.ctx, resign), name)
		}
	}
	s.store.failReads = nil
	req.Len(env.signedCheckpoints(), 1, "nothing was applied")

	// the signatures of the transaction cannot be read
	s.store.failReads = types.CheckpointSignaturesPrefixKey.Bytes()
	req.ErrorContains(env.sign(b, 30), errStoreRead.Error())
	req.ErrorContains(postResign(), errStoreRead.Error())
	s.store.failReads = nil

	// the checkpoint signed again cannot be stored, or buffered
	for _, prefix := range [][]byte{types.SignedCheckpointPrefixKey.Bytes(), types.BufferedCheckpointPrefixKey.Bytes()} {
		s.store.failWrites = prefix
		req.ErrorContains(postResign(), errStoreWrite.Error())
		req.ErrorContains(env.ackWaiting(a), errStoreWrite.Error())
	}
	s.store.failWrites = nil

	// the proposer cannot be read or changed
	env.stakeErr = errors.New("stake module failed")
	req.Error(env.sign(b, 30))
	env.stakeErr = nil
	req.Len(env.signedCheckpoints(), 1)
	req.NoError(env.sign(b, 30))

	// after the ack of the first, the next in line cannot be moved into the buffer
	s.store.failWrites = types.SignedCheckpointPrefixKey.Bytes()
	req.ErrorContains(env.ackWaiting(a), errStoreWrite.Error())
	s.store.failWrites = nil
	req.NoError(env.ackWaiting(a))
	req.Equal(b.RootHash, env.buffered().RootHash)
}

// A chain exported while checkpoints wait for Ethereum carries on from where it was once imported:
// the same checkpoints wait in the same order with their signatures, the next one continues the
// last one signed, and Ethereum's next ack still accepts the oldest.
func (s *KeeperTestSuite) TestSigningAheadSurvivesExportAndImport() {
	req := s.Require()
	env := s.setupStaking()
	first := env.signAhead()
	a := nextCheckpoint(first)
	b := nextCheckpoint(a)
	env.lists[19], env.lists[29] = stakeListWith(2), stakeListWith(3)
	req.NoError(s.checkpointKeeper.SetCheckpointSignatures(s.ctx, signaturesOf(1, 2)))
	req.NoError(env.sign(a, 20))
	req.NoError(s.checkpointKeeper.SetCheckpointSignatures(s.ctx, signaturesOf(3)))
	req.NoError(env.sign(b, 30))
	waiting := env.signedCheckpoints()

	exported := s.checkpointKeeper.ExportGenesis(s.ctx)

	s.SetupTest()
	env = s.setupStaking()
	s.ctx = s.ctx.WithBlockHeight(postForkHeight)
	s.checkpointKeeper.InitGenesis(s.ctx, exported)

	req.Equal(waiting, env.signedCheckpoints())
	req.Equal(a.RootHash, env.buffered().RootHash, "the oldest is what Ethereum is to accept next")
	_, err := s.checkpointKeeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
	req.NoError(err)
	req.True(waiting[1].StakeList.Equal(*env.weighedWith), "the next is weighed with the list of the last one signed")

	// the next continues the last one signed, not the last one accepted
	req.Error(env.sign(nextCheckpoint(first), 40))
	env.lists[39] = stakeListWith(4)
	req.NoError(env.sign(nextCheckpoint(b), 40))
	req.Len(env.signedCheckpoints(), 3)

	req.Error(env.ackAs(b, first.Id+1), "Ethereum accepts them in order")
	req.NoError(env.ackAs(a, first.Id+1))
	req.Equal(b.RootHash, env.buffered().RootHash)
	req.Len(env.signedCheckpoints(), 2)
}

// A checkpoint that most of the voting power signed is kept when its signers hold too little of
// what Ethereum counts: Ethereum can accept what was signed. It is marked short, no other is
// signed while it is, and what its list reflects waits, so that the leaving validators and old
// keys Ethereum still counts for it can sign it again.
func (s *KeeperTestSuite) TestShortCheckpointIsKept() {
	req := s.Require()
	env := s.setupStaking()
	first := env.signAhead()
	orig := helper.GetPurleyHeight()
	s.T().Cleanup(func() { helper.SetPurleyHeight(orig) })
	helper.SetPurleyHeight(1)

	a := nextCheckpoint(first)
	list := stakeListWith(2)
	env.lists[19] = list
	applied, shortfalls := len(env.signed), promtestutil.ToFloat64(metrics.CheckpointSignerShortfallTotal)
	req.NoError(s.checkpointKeeper.SetCheckpointSignatures(s.ctx, signaturesOf(1, 2)))
	req.NoError(env.signShort(a, 20))

	waiting := env.signedCheckpoints()
	req.Len(waiting, 1)
	req.True(waiting[0].Short)
	req.Equal(a.RootHash, waiting[0].Checkpoint.RootHash)
	req.True(list.Equal(waiting[0].StakeList))
	req.Equal(signaturesOf(1, 2).Signatures, waiting[0].Signatures)
	req.Equal(a.RootHash, env.buffered().RootHash)
	req.Equal(1, env.rotations)
	req.Len(env.signed, applied, "the exits and key changes its list reflects stay held")
	req.Equal(shortfalls+1, promtestutil.ToFloat64(metrics.CheckpointSignerShortfallTotal))

	// no other checkpoint is proposed, voted for or signed, with the same blocks or others
	for _, other := range []types.Checkpoint{nextCheckpoint(a), nextCheckpoint(first), testutil.GenRandCheckpoint(a.StartBlock, 99, a.Id)} {
		_, err := s.msgServer.Checkpoint(s.ctx, checkpointMsg(other))
		req.ErrorIs(err, types.ErrNoAck)
		req.ErrorContains(err, "short of what Ethereum counts")
		req.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(s.ctx, checkpointMsg(other)))
		req.Error(env.sign(other, 30))
	}
	req.Len(env.signedCheckpoints(), 1)

	// Ethereum accepts it all the same, from whoever sent it the signatures: Heimdall takes its
	// list as accepted, and what the list reflects takes effect now
	req.NoError(env.ackWaiting(a))
	req.Empty(env.signedCheckpoints())
	req.Len(env.signed, applied+1)
	req.True(list.Equal(env.signed[applied]))
	req.True(list.Equal(env.accepted[len(env.accepted)-1]))
	accepted, err := s.checkpointKeeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.True(list.Equal(*accepted))

	// a count that fails keeps the checkpoint too, as short
	b := nextCheckpoint(a)
	env.weightsErr = errors.New("unreadable stake")
	req.NoError(env.post(checkpointMsg(b), 41))
	env.weightsErr = nil
	req.True(env.signedCheckpoints()[0].Short)
	req.Len(env.signed, applied+1)

	// what the list reflects cannot be applied at the ack: nothing is accepted
	env.stakeErr = errors.New("stake module failed")
	req.Error(env.ackWaiting(b))
	env.stakeErr = nil
	req.Len(env.signedCheckpoints(), 1)
}
