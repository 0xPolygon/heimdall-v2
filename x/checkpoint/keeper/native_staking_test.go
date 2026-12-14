package keeper_test

import (
	"context"
	"errors"
	"strings"
	"time"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/mock"

	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	checkpointKeeper "github.com/0xPolygon/heimdall-v2/x/checkpoint/keeper"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/testutil"
	"github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	stakeTypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

const stakingForkHeight = 5

// stakingEnv is the checkpoint keeper past the native staking fork, with a stake module that
// serves one Polygon stake list per height and remembers the lists it was told were signed or
// accepted.
type stakingEnv struct {
	s        *KeeperTestSuite
	lists    map[uint64]stakeTypes.StakeList
	signed   []stakeTypes.StakeList
	accepted []stakeTypes.StakeList
	weights  []stakeTypes.SignerWeight
	// set to fail the count of what Ethereum weighs signatures with, and nothing else
	weightsErr error
	// the accepted list the stake module was last asked to weigh with
	weighedWith *stakeTypes.StakeList
	stakeErr    error
	// how many times the checkpoint proposer changed
	rotations int
	proposer  string
}

func (s *KeeperTestSuite) setupStaking() *stakingEnv {
	env := &stakingEnv{s: s, lists: map[uint64]stakeTypes.StakeList{}}

	helper.SetNativeStakingHeight(stakingForkHeight)
	s.T().Cleanup(func() { helper.SetNativeStakingHeight(0) })

	validatorSet := stakeSim.GetRandomValidatorSet(2)
	env.proposer = validatorSet.Proposer.Signer
	s.stakeKeeper.EXPECT().GetValidatorSet(gomock.Any()).AnyTimes().Return(validatorSet, nil)
	s.stakeKeeper.EXPECT().IncrementAccum(gomock.Any(), 1).AnyTimes().DoAndReturn(func(context.Context, int) error {
		env.rotations++
		return env.stakeErr
	})
	s.stakeKeeper.EXPECT().StakeListAt(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(func(_ context.Context, height uint64) (stakeTypes.StakeList, error) {
		return env.lists[height], env.stakeErr
	})
	s.stakeKeeper.EXPECT().ApplySignedStakeList(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(func(_ context.Context, list stakeTypes.StakeList) error {
		env.signed = append(env.signed, list)
		return env.stakeErr
	})
	s.stakeKeeper.EXPECT().AcceptStakeList(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(func(_ context.Context, list stakeTypes.StakeList) error {
		env.accepted = append(env.accepted, list)
		return env.stakeErr
	})
	s.stakeKeeper.EXPECT().CheckpointWeights(gomock.Any(), gomock.Any()).AnyTimes().DoAndReturn(func(_ context.Context, accepted *stakeTypes.StakeList) ([]stakeTypes.SignerWeight, error) {
		env.weighedWith = accepted
		return env.weights, errors.Join(env.stakeErr, env.weightsErr)
	})

	return env
}

func stakeListWith(validatorID uint64) stakeTypes.StakeList {
	return stakeTypes.StakeList{
		FromHeight: 1,
		Entries:    []stakeTypes.StakeListEntry{{ValidatorId: validatorID, Stake: math.NewInt(7), Migrated: math.ZeroInt()}},
		Nonces:     []stakeTypes.ReflectedNonce{{ValId: validatorID, Nonce: 3}},
	}
}

func checkpointMsg(checkpoint types.Checkpoint) *types.MsgCheckpoint {
	return types.NewMsgCheckpointBlock(checkpoint.Proposer, checkpoint.StartBlock, checkpoint.EndBlock, checkpoint.RootHash, checkpoint.RootHash, "1234")
}

// sign applies an approved checkpoint transaction that was in the block at txHeight, whose
// signers hold all of what Ethereum counts.
func (e *stakingEnv) sign(checkpoint types.Checkpoint, txHeight int64) error {
	keeper := e.s.checkpointKeeper
	signatures, err := keeper.GetCheckpointSignatures(e.s.ctx)
	if err == nil && len(signatures.Signatures) == 0 {
		signatures = signaturesOf(1)
		e.s.Require().NoError(keeper.SetCheckpointSignatures(e.s.ctx, signatures))
	}
	e.weights = nil
	for _, signature := range signatures.Signatures {
		e.weights = append(e.weights, stakeTypes.SignerWeight{Signer: common.BytesToAddress(signature.ValidatorAddress).Hex(), Weight: math.OneInt()})
	}

	return e.post(checkpointMsg(checkpoint), txHeight+1)
}

// signShort applies an approved checkpoint transaction that was in the block at txHeight, whose
// signers hold nothing of what Ethereum counts.
func (e *stakingEnv) signShort(checkpoint types.Checkpoint, txHeight int64) error {
	e.weights = []stakeTypes.SignerWeight{{Signer: common.Address{0xee}.Hex(), Weight: math.OneInt()}}

	return e.post(checkpointMsg(checkpoint), txHeight+1)
}

// signerWeight is what Ethereum counts for the signer signaturesOf gives the same byte.
func signerWeight(signer byte, weight int64) stakeTypes.SignerWeight {
	return stakeTypes.SignerWeight{Signer: common.BytesToAddress([]byte{signer}).Hex(), Weight: math.NewInt(weight)}
}

// borHas makes this node's Bor have the checkpoint's blocks and root.
func (e *stakingEnv) borHas(checkpoint types.Checkpoint) {
	caller := e.s.contractCaller
	caller.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(true, nil).Maybe()
	caller.On("GetRootHash", mock.Anything, checkpoint.StartBlock, checkpoint.EndBlock, mock.Anything).Return(checkpoint.RootHash, nil).Maybe()
}

// resign has the numbered checkpoint signed again at ctx by the given signers: the current
// proposer asks, this node votes for it, and the approved message is applied.
func (e *stakingEnv) resign(ctx sdk.Context, number uint64, signers ...byte) error {
	s := e.s
	msg := types.NewMsgCpResign(e.proposer, number)
	if _, err := s.msgServer.CheckpointResign(ctx, msg); err != nil {
		return err
	}
	s.Require().Equal(sidetxs.Vote_VOTE_YES, s.sideMsgCfg.GetSideHandler(msg)(ctx, msg))
	s.Require().NoError(s.checkpointKeeper.SetCheckpointSignatures(ctx, signaturesOf(signers...)))

	cached, write := ctx.CacheContext()
	err := s.sideMsgCfg.GetPostHandler(msg)(cached, msg, sidetxs.Vote_VOTE_YES)
	if err == nil {
		write()
	}

	return err
}

const ackNumber = 10000

func (e *stakingEnv) ack(checkpoint types.Checkpoint) error {
	return e.ackAs(checkpoint, ackNumber)
}

func (e *stakingEnv) ackAs(checkpoint types.Checkpoint, number uint64) error {
	msg := types.NewMsgCpAck(common.Address{1}.Hex(), number, checkpoint.Proposer, checkpoint.StartBlock, checkpoint.EndBlock, checkpoint.RootHash)
	return e.post(&msg, 50)
}

// post runs a post-handler the way PreBlocker does: its writes are kept only if it succeeds.
func (e *stakingEnv) post(msg sdk.Msg, height int64) error {
	ctx, write := e.s.ctx.WithBlockHeight(height).CacheContext()
	err := e.s.sideMsgCfg.GetPostHandler(msg)(ctx, msg, sidetxs.Vote_VOTE_YES)
	if err == nil {
		write()
	}
	return err
}

func (e *stakingEnv) signedCheckpoints() []types.SignedCheckpoint {
	signed, err := e.s.checkpointKeeper.GetSignedCheckpoints(e.s.ctx)
	e.s.Require().NoError(err)
	return signed
}

func (s *KeeperTestSuite) TestCheckpointSignBytes() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()
	env.lists[stakingForkHeight-1] = stakeListWith(1)
	env.lists[stakingForkHeight] = stakeListWith(2)
	msg := checkpointMsg(testutil.GenRandCheckpoint(0, 256, 1))

	signBytes, err := keeper.CheckpointSignBytes(s.ctx, stakingForkHeight-1, msg)
	req.NoError(err)
	req.Equal(msg.GetSideSignBytes(), signBytes, "before the fork validators sign the checkpoint's six fields")

	signBytes, err = keeper.CheckpointSignBytes(s.ctx, stakingForkHeight, msg)
	req.NoError(err)
	req.Len(signBytes, 224)
	req.Equal(msg.GetSideSignBytes(), signBytes[:192])
	req.Equal(stakeListWith(1).Hash(), signBytes[192:], "a transaction in the fork block carries the list as of the block before")

	signBytes, err = keeper.CheckpointSignBytes(s.ctx, stakingForkHeight+1, msg)
	req.NoError(err)
	req.Equal(stakeListWith(2).Hash(), signBytes[192:])

	signBytes, err = keeper.CheckpointSignBytes(s.ctx, stakingForkHeight+2, msg)
	req.NoError(err)
	req.Equal(stakeTypes.StakeList{}.Hash(), signBytes[192:], "with nothing on Polygon the hash is the empty list's")

	env.stakeErr = errors.New("unreadable list")
	_, err = keeper.CheckpointSignBytes(s.ctx, stakingForkHeight, msg)
	req.Error(err)
}

func (s *KeeperTestSuite) TestSignedByEthereumMajority() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()

	a, b, c := common.Address{0xa}, common.Address{0xb}, common.Address{0xc}
	env.weights = []stakeTypes.SignerWeight{
		{Signer: a.Hex(), Weight: math.NewInt(100)},
		{Signer: b.Hex(), Weight: math.NewInt(100)},
		{Signer: c.Hex(), Weight: math.NewInt(100)},
	}
	signedBy := func(signers ...common.Address) bool {
		var signatures types.CheckpointSignatures
		for _, signer := range signers {
			signatures.Signatures = append(signatures.Signatures, types.CheckpointSignature{ValidatorAddress: signer.Bytes()})
		}
		signed, err := keeper.SignedByEthereumMajority(s.ctx, signatures)
		req.NoError(err)
		return signed
	}

	req.True(signedBy(a, b, c))
	req.False(signedBy(a, b), "exactly two thirds is not more than two thirds")
	req.Nil(env.weighedWith, "until Ethereum has accepted a list it counts its ledger alone")
	req.False(signedBy())
	req.False(signedBy(a, a, a, b), "a signer counts once")
	req.False(signedBy(a, b, common.Address{0xd}), "a signer Ethereum does not count adds nothing")

	env.weights[2].Weight = math.NewInt(99)
	req.True(signedBy(a, b), "200 of 299")
	req.False(signedBy(a, c), "199 of 299")

	env.weights = nil
	req.False(signedBy(a, b, c), "nothing to count")

	env.stakeErr = errors.New("unreadable stake")
	_, err := keeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
	req.Error(err)
}

func (s *KeeperTestSuite) TestSignedCheckpointsAndAcks() {
	req, keeper := s.Require(), s.checkpointKeeper
	env := s.setupStaking()

	first := testutil.GenRandCheckpoint(0, 256, 1)
	listA := stakeListWith(1)
	env.lists[9], env.lists[19] = listA, stakeListWith(2)

	// a checkpoint voted on before the fork is not recorded
	req.NoError(env.sign(first, stakingForkHeight-1))
	req.Empty(env.signedCheckpoints())
	req.Empty(env.signed)
	req.NoError(keeper.FlushCheckpointBuffer(s.ctx))

	// the same checkpoint, in block 10, carries the list as of block 9
	req.NoError(env.sign(first, 10))
	signed := env.signedCheckpoints()
	req.Len(signed, 1)
	req.Equal(first.EndBlock, signed[0].Checkpoint.EndBlock)
	req.Equal(listA.Hash(), signed[0].SignData[192:])
	req.True(listA.Equal(signed[0].StakeList))
	req.Len(env.signed, 1, "what the list reflects takes effect once the checkpoint is signed")
	req.True(listA.Equal(env.signed[0]))

	// its buffer expires, and still no other checkpoint replaces it: Ethereum can accept it
	// from anyone who has the signatures
	orig := helper.GetPurleyHeight()
	s.T().Cleanup(func() { helper.SetPurleyHeight(orig) })
	helper.SetPurleyHeight(1)
	longer := testutil.GenRandCheckpoint(0, 300, 1)
	s.ctx = s.ctx.WithBlockHeight(20).WithBlockTime(s.ctx.BlockTime().Add(1000 * time.Hour))
	_, err := s.msgServer.Checkpoint(s.ctx, checkpointMsg(longer))
	req.ErrorIs(err, types.ErrNoAck)
	req.ErrorContains(err, "not replaced")
	req.Equal(sidetxs.Vote_VOTE_NO, s.sideHandler(s.ctx, checkpointMsg(longer)))
	req.ErrorContains(env.sign(longer, 20), "not replaced")
	req.Len(env.signedCheckpoints(), 1)
	req.Equal(first.RootHash, env.buffered().RootHash)
	res0, err := checkpointKeeper.NewQueryServer(keeper).GetSignedCheckpoints(s.ctx, &types.QuerySignedCheckpointsRequest{})
	req.NoError(err)
	req.Len(res0.SignedCheckpoints, 1)
	req.Nil(res0.AcceptedStakeList)

	// an ack for a checkpoint nobody signed is refused, and changes nothing
	req.Error(env.ack(longer))
	req.Len(env.signedCheckpoints(), 1)
	req.Empty(env.accepted)
	accepted, err := keeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.Nil(accepted)

	// nor is an ack that names another proposer for the same blocks and root: that is not the
	// checkpoint validators signed, and its list is not known
	otherProposer := first
	otherProposer.Proposer = "0x00000000000000000000000000000000000000f1"
	req.ErrorContains(env.ack(otherProposer), "ack is not for checkpoint")
	req.Len(env.signedCheckpoints(), 1)
	req.Empty(env.accepted)

	// Ethereum accepts the one that was signed, however the ack spells its proposer
	first.Proposer = strings.ToUpper(first.Proposer)
	req.NoError(env.ack(first))
	stored, err := keeper.GetCheckpointByNumber(s.ctx, ackNumber)
	req.NoError(err)
	req.Equal(first.EndBlock, stored.EndBlock)
	req.Equal(first.RootHash, stored.RootHash)
	req.Empty(env.signedCheckpoints())
	req.Len(env.accepted, 1)
	req.True(listA.Equal(env.accepted[0]), "Ethereum now holds the first checkpoint's list")
	accepted, err = keeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.True(listA.Equal(*accepted))

	// from now on Ethereum's count uses that list
	_, err = keeper.SignedByEthereumMajority(s.ctx, types.CheckpointSignatures{})
	req.NoError(err)
	req.True(listA.Equal(*env.weighedWith))

	// the bridge reads what to submit the next checkpoint with
	res, err := checkpointKeeper.NewQueryServer(keeper).GetSignedCheckpoints(s.ctx, &types.QuerySignedCheckpointsRequest{})
	req.NoError(err)
	req.Empty(res.SignedCheckpoints)
	req.True(listA.Equal(*res.AcceptedStakeList))

	// export and import keep the accepted list and a signed checkpoint
	next := testutil.GenRandCheckpoint(first.EndBlock+1, 256, 2)
	req.NoError(env.sign(next, 30))
	exported := keeper.ExportGenesis(s.ctx)
	req.Len(exported.SignedCheckpoints, 1)
	req.True(listA.Equal(*exported.AcceptedStakeList))

	s.SetupTest()
	s.checkpointKeeper.InitGenesis(s.ctx, exported)
	reimported := s.checkpointKeeper.ExportGenesis(s.ctx)
	req.Equal(exported.SignedCheckpoints[0].SignData, reimported.SignedCheckpoints[0].SignData)
	req.True(exported.AcceptedStakeList.Equal(*reimported.AcceptedStakeList))
}

func (s *KeeperTestSuite) TestSignedCheckpointStakeFailures() {
	req := s.Require()
	env := s.setupStaking()
	checkpoint := testutil.GenRandCheckpoint(0, 256, 1)

	env.stakeErr = errors.New("stake module failed")
	req.Error(env.sign(checkpoint, 10), "a checkpoint whose list cannot be read or applied is not buffered")

	env.stakeErr = nil
	req.NoError(env.sign(checkpoint, 10))
	env.stakeErr = errors.New("stake module failed")
	req.Error(env.ack(checkpoint), "nor is one accepted whose list cannot be recorded")
	_, err := s.checkpointKeeper.GetCheckpointByNumber(s.ctx, ackNumber)
	req.Error(err)
}
