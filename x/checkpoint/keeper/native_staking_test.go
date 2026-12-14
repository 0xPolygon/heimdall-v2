package keeper_test

import (
	"context"
	"errors"

	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"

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
	listA, listB := stakeListWith(1), stakeListWith(2)
	env.lists[9], env.lists[19] = listA, listB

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

	// its buffer expires and a longer checkpoint, with a later list, replaces it
	longer := testutil.GenRandCheckpoint(0, 300, 1)
	req.NoError(keeper.FlushCheckpointBuffer(s.ctx))
	req.NoError(env.sign(longer, 20))
	req.Len(env.signedCheckpoints(), 2, "both stay signed until Ethereum accepts one")
	res0, err := checkpointKeeper.NewQueryServer(keeper).GetSignedCheckpoints(s.ctx, &types.QuerySignedCheckpointsRequest{})
	req.NoError(err)
	req.Len(res0.SignedCheckpoints, 2)
	req.Nil(res0.AcceptedStakeList)

	// an ack for a checkpoint nobody signed is refused, and changes nothing
	unsigned := testutil.GenRandCheckpoint(0, 280, 1)
	req.Error(env.ack(unsigned))
	req.Len(env.signedCheckpoints(), 2)
	req.Empty(env.accepted)
	accepted, err := keeper.GetAcceptedStakeList(s.ctx)
	req.NoError(err)
	req.Nil(accepted)

	// Ethereum accepts the earlier one, not the buffered one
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
