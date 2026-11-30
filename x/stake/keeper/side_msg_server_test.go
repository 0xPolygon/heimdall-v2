package keeper_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"math/rand"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log"
	"cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec/address"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
	"github.com/0xPolygon/heimdall-v2/contracts/stakinginfo"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/sidetxs"
	stakeSim "github.com/0xPolygon/heimdall-v2/x/stake/testutil"
	"github.com/0xPolygon/heimdall-v2/x/stake/types"
)

var addressCodec = address.HexCodec{}

func (s *KeeperTestSuite) sideHandler(ctx sdk.Context, msg sdk.Msg) sidetxs.Vote {
	cfg := s.sideMsgCfg
	return cfg.GetSideHandler(msg)(ctx, msg)
}

func (s *KeeperTestSuite) postHandler(ctx sdk.Context, msg sdk.Msg, vote sidetxs.Vote) {
	cfg := s.sideMsgCfg
	_ = cfg.GetPostHandler(msg)(ctx, msg, vote)
}

func (s *KeeperTestSuite) TestSideHandleMsgValidatorJoin() {
	ctx, req, cmKeeper, contractCaller, sideHandler := s.ctx, s.Require(), s.cmKeeper, s.contractCaller, s.sideHandler

	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	txHash := common.Hash{}.Bytes()
	index := simulation.RandIntBetween(r, 0, 100)
	logIndex := uint64(index)
	validatorId := uint64(1)
	amount, _ := big.NewInt(0).SetString("1000000000000000000", 10)

	pubKey := secp256k1.GenPrivKey().PubKey()
	req.NotNil(pubKey)

	addr := pubKey.Address()

	chainParams, err := cmKeeper.GetParams(ctx)
	req.NoError(err)

	blockNumber := big.NewInt(10)
	nonce := big.NewInt(3)

	contractCaller.Mock = mock.Mock{}

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)
		contractCaller.On("GetStakeManagerInstance", chainParams.ChainParams.StakingManagerAddress).Return(&stakemanager.Stakemanager{}, nil)
		contractCaller.On("GetValidatorInfo", mock.Anything, validatorId, mock.Anything).Return(types.Validator{ValId: validatorId}, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_YES)
	})

	s.Run("No receipt", func() {
		contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(nil, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("No EventLog", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(nil, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Signer pubKey", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			secp256k1.GenPrivKey().PubKey(),
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Signer addr", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address{},
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Validator Id", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			uint64(10),
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     big.NewInt(1),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Activation Epoch", func() {
		contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(10),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Amount", func() {
		s.contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(100000000000000000),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Block Number", func() {
		contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			uint64(20),
			nonce.Uint64(),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid nonce", func() {
		s.contractCaller.Mock = mock.Mock{}

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			uint64(9),
		)

		req.NoError(err)

		stakingInfoStaked := &stakinginfo.StakinginfoStaked{
			Signer:          common.Address(addr.Bytes()),
			ValidatorId:     new(big.Int).SetUint64(validatorId),
			Nonce:           nonce,
			ActivationEpoch: big.NewInt(1),
			Amount:          amount,
			Total:           big.NewInt(10),
			SignerPubkey:    pubKey.Bytes()[1:],
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)

		result := sideHandler(ctx, msgValJoin)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	mainChainTests := []struct {
		name         string
		instanceErr  error
		validator    types.Validator
		validatorErr error
		panics       bool
	}{
		{name: "Exit started on main chain", validator: types.Validator{ValId: validatorId, EndEpoch: 5}},
		{name: "Stake claimed on main chain", validatorErr: errors.New("amount must be more than 1 token")},
		{name: "Stake manager instance unavailable", instanceErr: errors.New("dial failed")},
		{name: "Main chain client panics", panics: true},
	}

	for _, tc := range mainChainTests {
		s.Run(tc.name, func() {
			contractCaller.Mock = mock.Mock{}

			txReceipt := &ethTypes.Receipt{
				BlockNumber: blockNumber,
			}

			msgValJoin, err := types.NewMsgValidatorJoin(
				addr.String(),
				validatorId,
				uint64(1),
				math.NewInt(int64(1000000000000000000)),
				pubKey,
				txHash,
				logIndex,
				blockNumber.Uint64(),
				nonce.Uint64(),
			)
			req.NoError(err)

			stakingInfoStaked := &stakinginfo.StakinginfoStaked{
				Signer:          common.Address(addr.Bytes()),
				ValidatorId:     new(big.Int).SetUint64(validatorId),
				Nonce:           nonce,
				ActivationEpoch: big.NewInt(1),
				Amount:          amount,
				Total:           big.NewInt(10),
				SignerPubkey:    pubKey.Bytes()[1:],
			}

			contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
			contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)
			contractCaller.On("GetStakeManagerInstance", chainParams.ChainParams.StakingManagerAddress).Return(&stakemanager.Stakemanager{}, tc.instanceErr)
			call := contractCaller.On("GetValidatorInfo", mock.Anything, validatorId, mock.Anything).Return(tc.validator, tc.validatorErr)
			if tc.panics {
				call.Run(func(mock.Arguments) { panic("malformed response") })
			}

			var logs bytes.Buffer
			result := sideHandler(ctx.WithLogger(log.NewLogger(&logs)), msgValJoin)
			req.Equal(sidetxs.Vote_VOTE_NO, result)
			req.Equal(tc.instanceErr != nil, strings.Contains(logs.String(), "Error getting the stake manager instance"))
		})
	}

	otherPubKey := secp256k1.GenPrivKey().PubKey()
	badPrefixPubKey := append([]byte{0x05}, pubKey.Bytes()[1:]...)

	mismatchTests := []struct {
		name   string
		mutate func(msg *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked)
	}{
		{
			name: "Signer pubkey length",
			mutate: func(msg *types.MsgValidatorJoin, _ *stakinginfo.StakinginfoStaked) {
				msg.SignerPubKey = msg.SignerPubKey[:33]
			},
		},
		{
			name:   "Signer address",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) { event.Signer = common.Address{} },
		},
		{
			name: "Signer pubkey first byte",
			mutate: func(msg *types.MsgValidatorJoin, _ *stakinginfo.StakinginfoStaked) {
				msg.SignerPubKey = badPrefixPubKey
			},
		},
		{
			name: "Signer pubkey",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) {
				event.SignerPubkey = otherPubKey.Bytes()[1:]
			},
		},
		{
			name: "Validator id",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) {
				event.ValidatorId = big.NewInt(2)
			},
		},
		{
			name: "Activation epoch",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) {
				event.ActivationEpoch = big.NewInt(2)
			},
		},
		{
			name: "Amount",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) {
				event.Amount = new(big.Int).Mul(amount, big.NewInt(2))
			},
		},
		{
			name:   "Nonce",
			mutate: func(_ *types.MsgValidatorJoin, event *stakinginfo.StakinginfoStaked) { event.Nonce = big.NewInt(4) },
		},
	}

	for _, tc := range mismatchTests {
		s.Run("Mismatch with staked validator: "+tc.name, func() {
			contractCaller.Mock = mock.Mock{}

			txReceipt := &ethTypes.Receipt{
				BlockNumber: blockNumber,
			}

			msgValJoin, err := types.NewMsgValidatorJoin(
				addr.String(),
				validatorId,
				uint64(1),
				math.NewInt(int64(1000000000000000000)),
				pubKey,
				txHash,
				logIndex,
				blockNumber.Uint64(),
				nonce.Uint64(),
			)
			req.NoError(err)

			stakingInfoStaked := &stakinginfo.StakinginfoStaked{
				Signer:          common.Address(addr.Bytes()),
				ValidatorId:     new(big.Int).SetUint64(validatorId),
				Nonce:           nonce,
				ActivationEpoch: big.NewInt(1),
				Amount:          amount,
				Total:           big.NewInt(10),
				SignerPubkey:    pubKey.Bytes()[1:],
			}
			tc.mutate(msgValJoin, stakingInfoStaked)

			contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(txHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
			contractCaller.On("DecodeValidatorJoinEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, msgValJoin.LogIndex).Return(stakingInfoStaked, nil)
			contractCaller.On("GetStakeManagerInstance", chainParams.ChainParams.StakingManagerAddress).Return(&stakemanager.Stakemanager{}, nil)
			contractCaller.On("GetValidatorInfo", mock.Anything, validatorId, mock.Anything).Return(types.Validator{ValId: validatorId}, nil)

			result := sideHandler(ctx, msgValJoin)
			req.Equal(sidetxs.Vote_VOTE_NO, result)
		})
	}
}

func (s *KeeperTestSuite) TestSideHandleMsgSignerUpdate() {
	ctx, keeper, req, checkpointKeeper, cmKeeper := s.ctx, s.stakeKeeper, s.Require(), s.checkpointKeeper, s.cmKeeper
	contractCaller, sideHandler := s.contractCaller, s.sideHandler

	nonce := big.NewInt(5)
	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).AnyTimes().Return(uint64(1), nil)

	oldValSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)

	oldSigner := oldValSet.Validators[0]
	newSigner := stakeSim.GenRandomVals(2, 0, 10, 10, false, 1, nonce.Uint64()-1)
	newSigner[0].ValId = oldSigner.ValId
	newSigner[0].VotingPower = oldSigner.VotingPower
	chainParams, err := cmKeeper.GetParams(ctx)
	req.NoError(err)

	blockNumber := big.NewInt(10)

	oldSignerBytes, err := addressCodec.StringToBytes(oldSigner.Signer)
	req.NoError(err)

	oldSignerAddress := common.BytesToAddress(oldSignerBytes)

	newSigner0Bytes, err := addressCodec.StringToBytes(newSigner[0].Signer)
	req.NoError(err)

	newSigner0Address := common.BytesToAddress(newSigner0Bytes)

	// gen msg
	msgTxHash := common.Hash{}.Bytes()

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}

		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    newSigner0Address,
			SignerPubkey: newSigner[0].PubKey[1:],
		}

		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_YES, "Side tx handler should Pass")
	})

	s.Run("No event log", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(nil, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid BlockNumber", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(
			newSigner[0].Signer,
			oldSigner.ValId,
			newSigner[0].PubKey,
			msgTxHash,
			0,
			uint64(9),
			nonce.Uint64(),
		)

		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    newSigner0Address,
			SignerPubkey: newSigner[0].PubKey[1:],
		}
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid validator", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, uint64(6), newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    newSigner0Address,
			SignerPubkey: newSigner[0].PubKey[1:],
		}
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid signer pubKey", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[1].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    newSigner0Address,
			SignerPubkey: newSigner[0].PubKey[1:],
		}
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid new signer address", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(common.Address{}.Hex(), oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    common.Address{},
			SignerPubkey: newSigner[0].PubKey[1:],
		}
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := s.sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid nonce", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), uint64(12))
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: blockNumber}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		signerUpdateEvent := &stakinginfo.StakinginfoSignerChange{
			ValidatorId:  new(big.Int).SetUint64(oldSigner.ValId),
			Nonce:        nonce,
			OldSigner:    oldSignerAddress,
			NewSigner:    newSigner0Address,
			SignerPubkey: newSigner[0].PubKey[1:],
		}
		contractCaller.On("DecodeSignerUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(signerUpdateEvent, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})
}

func (s *KeeperTestSuite) TestSideHandleMsgValidatorExit() {
	keeper, checkpointKeeper, cmKeeper, sideHandler := s.stakeKeeper, s.checkpointKeeper, s.cmKeeper, s.sideHandler
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	nonce := big.NewInt(9)
	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).AnyTimes().Return(uint64(1), nil)

	validators := keeper.GetCurrentValidators(ctx)
	msgTxHash := common.Hash{}.Bytes()
	chainParams, err := cmKeeper.GetParams(ctx)
	req.NoError(err)
	logIndex := uint64(0)
	blockNumber := big.NewInt(10)

	validator0Bytes, err := addressCodec.StringToBytes(validators[0].Signer)
	req.NoError(err)

	validator0Address := common.BytesToAddress(validator0Bytes)

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)
		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}
		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_YES, "Side tx handler should Fail")
	})

	s.Run("No Receipt", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(nil, nil)

		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)
		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}
		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("No event log", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(nil, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid BlockNumber", func() {
		contractCaller.Mock = mock.Mock{}
		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)

		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}
		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			uint64(5),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid validatorId", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)
		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}
		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			uint64(66),
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid DeactivationEpoch", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)
		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			uint64(1000),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Nonce", func() {
		contractCaller.Mock = mock.Mock{}
		txReceipt := &ethTypes.Receipt{
			BlockNumber: blockNumber,
		}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		amount, _ := big.NewInt(0).SetString("10000000000000000000", 10)
		stakingInfoUnstakeInit := &stakinginfo.StakinginfoUnstakeInit{
			User:              validator0Address,
			ValidatorId:       big.NewInt(0).SetUint64(validators[0].ValId),
			Nonce:             nonce,
			DeactivationEpoch: big.NewInt(10),
			Amount:            amount,
		}
		validators[0].EndEpoch = 10

		contractCaller.On("DecodeValidatorExitEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, logIndex).Return(stakingInfoUnstakeInit, nil)

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			uint64(6),
		)
		req.NoError(err)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})
}

func (s *KeeperTestSuite) TestSideHandleMsgStakeUpdate() {
	keeper, checkpointKeeper, cmKeeper, sideHandler := s.stakeKeeper, s.checkpointKeeper, s.cmKeeper, s.sideHandler
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	nonce := big.NewInt(1)
	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).AnyTimes().Return(uint64(1), nil)

	oldValSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)

	oldVal := oldValSet.Validators[0]

	chainParams, err := cmKeeper.GetParams(ctx)
	req.NoError(err)

	msgTxHash := common.Hash{}.Bytes()
	blockNumber := big.NewInt(10)

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_YES, "Side tx handler should succeed")
	})

	s.Run("No Receipt", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(nil, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("No event log", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}

		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(nil, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid BlockNumber", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			uint64(15),
			nonce.Uint64())
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid ValidatorID", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			uint64(13),
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())

		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Amount", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(200000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())

		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})

	s.Run("Invalid Nonce", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			uint64(9))
		req.NoError(err)

		txReceipt := &ethTypes.Receipt{BlockNumber: big.NewInt(10)}
		contractCaller.On("GetConfirmedTxReceipt", mock.Anything, common.Hash(msgTxHash), chainParams.MainChainTxConfirmations).Return(txReceipt, nil)

		stakingInfoStakeUpdate := &stakinginfo.StakinginfoStakeUpdate{
			ValidatorId: new(big.Int).SetUint64(oldVal.ValId),
			NewAmount:   new(big.Int).SetInt64(2000000000000000000),
			Nonce:       nonce,
		}
		contractCaller.On("DecodeValidatorStakeUpdateEvent", chainParams.ChainParams.StakingInfoAddress, txReceipt, uint64(0)).Return(stakingInfoStakeUpdate, nil)

		result := sideHandler(ctx, msg)
		req.Equal(result, sidetxs.Vote_VOTE_NO, "Side tx handler should Fail")
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgValidatorJoin() {
	keeper, postHandler := s.stakeKeeper, s.postHandler
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	txHash := common.Hash{}.Bytes()
	index := simulation.RandIntBetween(r, 0, 100)
	logIndex := uint64(index)
	validatorId := uint64(1)

	pubKey := secp256k1.GenPrivKey().PubKey()
	addr := pubKey.Address()

	blockNumber := big.NewInt(10)
	nonce := big.NewInt(3)

	s.Run("No Result", func() {
		contractCaller.Mock = mock.Mock{}

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		postHandler(ctx, msgValJoin, sidetxs.Vote_VOTE_NO)

		_, err = keeper.GetValidatorFromValID(ctx, validatorId)
		req.Errorf(err, "Should not add validator")
	})

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}
		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)

		req.NoError(err)

		postHandler(ctx, msgValJoin, sidetxs.Vote_VOTE_YES)

		actualResult, err := keeper.GetValidatorFromValID(ctx, validatorId)
		req.Nil(err, "Should add validator")
		req.NotNilf(actualResult, "got %v", actualResult)
	})

	s.Run("Replay", func() {
		contractCaller.Mock = mock.Mock{}
		blockNumber = big.NewInt(11)

		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1000000000000000000)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		postHandler(ctx, msgValJoin, sidetxs.Vote_VOTE_YES)

		actualResult, err := keeper.GetValidatorFromValID(ctx, validatorId)
		req.Nil(err, "Should add validator")
		req.NotNil(actualResult, "got %v", actualResult)

		postHandler(ctx, msgValJoin, sidetxs.Vote_VOTE_YES)
	})

	s.Run("Invalid Power", func() {
		contractCaller.Mock = mock.Mock{}
		msgValJoin, err := types.NewMsgValidatorJoin(
			addr.String(),
			validatorId,
			uint64(1),
			math.NewInt(int64(1)),
			pubKey,
			txHash,
			logIndex,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		postHandler(ctx, msgValJoin, sidetxs.Vote_VOTE_YES)
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgSignerUpdate() {
	keeper, postHandler, checkpointKeeper, bankKeeper := s.stakeKeeper, s.postHandler, s.checkpointKeeper, s.bankKeeper
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	nonce := big.NewInt(5)
	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).AnyTimes().Return(uint64(1), nil)

	oldValSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)

	oldSigner := oldValSet.Validators[0]
	newSigner := stakeSim.GenRandomVals(1, 0, 10, 10, false, 1, nonce.Uint64())
	newSigner[0].ValId = oldSigner.ValId
	newSigner[0].VotingPower = oldSigner.VotingPower
	blockNumber := big.NewInt(10)

	// gen msg
	msgTxHash := common.Hash{}.Bytes()

	s.Run("No Success", func() {
		amount := math.NewInt(1)
		coin := sdk.Coin{
			Denom:  "pol",
			Amount: amount,
		}
		bankKeeper.EXPECT().GetBalance(ctx, gomock.Any(), gomock.Any()).Times(1).Return(coin)
		bankKeeper.EXPECT().SendCoins(ctx, gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(nil)
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		postHandler(ctx, msg, sidetxs.Vote_VOTE_NO)
	})

	s.Run("Negative amount", func() {
		amount := math.NewInt(-1)
		coin := sdk.Coin{
			Denom:  "pol",
			Amount: amount,
		}
		bankKeeper.EXPECT().GetBalance(ctx, gomock.Any(), gomock.Any()).Times(1).Return(coin)

		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())
		req.NoError(err)

		postHandler(ctx, msg, sidetxs.Vote_VOTE_YES)
	})

	s.Run("Success", func() {
		amount := math.NewInt(1)
		coin := sdk.Coin{
			Denom:  "pol",
			Amount: amount,
		}
		bankKeeper.EXPECT().GetBalance(ctx, gomock.Any(), gomock.Any()).Times(1).Return(coin)
		bankKeeper.EXPECT().SendCoins(ctx, gomock.Any(), gomock.Any(), gomock.Any()).Times(1).Return(nil)

		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgSignerUpdate(newSigner[0].Signer, oldSigner.ValId, newSigner[0].PubKey, msgTxHash, 0, blockNumber.Uint64(), nonce.Uint64())

		postHandler(ctx, msg, sidetxs.Vote_VOTE_YES)

		newValidators := keeper.GetCurrentValidators(ctx)
		req.Equal(len(oldValSet.Validators), len(newValidators), "Number of current validators should be equal")

		setUpdates := types.GetUpdatedValidators(&oldValSet, keeper.GetAllValidators(ctx), 5)
		err = oldValSet.UpdateWithChangeSet(setUpdates)
		req.NoError(err)
		err = keeper.UpdateValidatorSetInStore(ctx, oldValSet)
		req.NoError(err)

		ValFrmID, err := keeper.GetValidatorFromValID(ctx, oldSigner.ValId)
		req.NoErrorf(err, "new signer should be found")
		req.Equal(ValFrmID.Signer, newSigner[0].Signer, "New Signer should be mapped to old validator ID")
		req.Equalf(ValFrmID.VotingPower, oldSigner.VotingPower, "VotingPower of new signer %v should be equal to old signer %v", ValFrmID.VotingPower, oldSigner.VotingPower)

		removedVal, err := keeper.GetValidatorInfo(ctx, oldSigner.Signer)
		req.Empty(err, "deleted validator should be found, got %v", err)
		req.Equal(removedVal.VotingPower, int64(0), "removed validator VotingPower should be zero")
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgValidatorExit() {
	keeper, postHandler, checkpointKeeper, bankKeeper := s.stakeKeeper, s.postHandler, s.checkpointKeeper, s.bankKeeper
	ctx, req := s.ctx, s.Require()
	nonce := big.NewInt(9)

	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).Times(2).Return(uint64(1), nil)

	amount := math.NewInt(1)

	coin := sdk.Coin{
		Denom:  "pol",
		Amount: amount,
	}

	bankKeeper.EXPECT().GetBalance(ctx, gomock.Any(), gomock.Any()).AnyTimes().Return(coin)
	bankKeeper.EXPECT().SendCoins(ctx, gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes().Return(nil)

	validators := keeper.GetCurrentValidators(ctx)
	msgTxHash := common.Hash{}.Bytes()
	blockNumber := big.NewInt(10)

	s.Run("No Success", func() {
		validators[0].EndEpoch = 10

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		postHandler(ctx, msg, sidetxs.Vote_VOTE_NO)
	})

	s.Run("Success", func() {
		validators[0].EndEpoch = 10

		msg, err := types.NewMsgValidatorExit(
			validators[0].Signer,
			validators[0].ValId,
			validators[0].EndEpoch,
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64(),
		)
		req.NoError(err)

		currentVals := keeper.GetCurrentValidators(ctx)
		req.Equal(4, len(currentVals), "Number of current validators should exist before epoch passes")

		postHandler(ctx, msg, sidetxs.Vote_VOTE_YES)

		checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).Return(uint64(20), nil).Times(1)
		currentVals = keeper.GetCurrentValidators(ctx)
		req.Equal(3, len(currentVals), "Number of current validators should reduce after epoch passes")
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgStakeUpdate() {
	keeper, postHandler, checkpointKeeper := s.stakeKeeper, s.postHandler, s.checkpointKeeper
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	nonce := big.NewInt(1)
	// pass 0 as time alive to generate the non-deactivated validators
	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, nonce.Uint64()-1)
	checkpointKeeper.EXPECT().GetAckCount(ctx).AnyTimes().Return(uint64(1), nil)

	oldValSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)

	oldVal := oldValSet.Validators[0]

	msgTxHash := common.Hash{}.Bytes()
	blockNumber := big.NewInt(10)
	newAmount := new(big.Int).SetInt64(2000000000000000000)

	s.Run("No result", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())
		req.NoError(err)

		postHandler(ctx, msg, sidetxs.Vote_VOTE_NO)

		updatedVal, err := keeper.GetValidatorInfo(ctx, oldVal.Signer)
		req.Empty(err, "unable to fetch validator info %v-", err)

		actualPower, err := helper.GetPowerFromAmount(newAmount)
		req.NoError(err)
		req.NotEqual(actualPower.Int64(), updatedVal.VotingPower, "Validator VotingPower should be updated to %v", newAmount.Uint64())
	})

	s.Run("Success", func() {
		contractCaller.Mock = mock.Mock{}
		msg, err := types.NewMsgStakeUpdate(
			oldVal.Signer,
			oldVal.ValId,
			math.NewInt(int64(2000000000000000000)),
			msgTxHash,
			0,
			blockNumber.Uint64(),
			nonce.Uint64())
		req.NoError(err)

		postHandler(ctx, msg, sidetxs.Vote_VOTE_YES)

		updatedVal, err := keeper.GetValidatorInfo(ctx, oldVal.Signer)
		req.Empty(err, "unable to fetch validator info %v-", err)

		actualPower, err := helper.GetPowerFromAmount(new(big.Int).SetInt64(2000000000000000000))
		req.NoError(err)
		req.Equal(actualPower.Int64(), updatedVal.VotingPower, "Validator VotingPower should be updated to %v", newAmount.Uint64())
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgStakeUpdate_ExitedValidator() {
	keeper, postHandler, checkpointKeeper := s.stakeKeeper, s.postHandler, s.checkpointKeeper
	ctx, req, contractCaller := s.ctx, s.Require(), s.contractCaller

	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, 0)
	checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	valSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)
	exitedVal := valSet.Validators[0]

	// Simulate a validator that has already exited: deactivated with zeroed
	// voting power, as left by the validator-exit post-handler.
	exitedVal.EndEpoch = 1
	exitedVal.VotingPower = 0

	newAmount := math.NewInt(2000000000000000000)
	expectedPower, err := helper.GetPowerFromAmount(newAmount.BigInt())
	req.NoError(err)

	const zurichHeight = 100
	helper.SetZurichHardforkHeight(zurichHeight)
	defer helper.SetZurichHardforkHeight(0)

	s.Run("post-zurich: voting power is not restored", func() {
		exitedVal.Nonce = 5
		req.NoError(keeper.AddValidator(ctx, *exitedVal))
		contractCaller.Mock = mock.Mock{}

		msg, err := types.NewMsgStakeUpdate(exitedVal.Signer, exitedVal.ValId, newAmount, common.Hash{}.Bytes(), 0, 20, exitedVal.Nonce+1)
		req.NoError(err)

		ctxAtFork := ctx.WithBlockHeight(zurichHeight)
		postHandler(ctxAtFork, msg, sidetxs.Vote_VOTE_YES)

		updatedVal, err := keeper.GetValidatorInfo(ctxAtFork, exitedVal.Signer)
		req.NoError(err)
		req.Equal(int64(0), updatedVal.VotingPower, "exited validator power must stay zero post-Zurich")
		req.Equal(exitedVal.Nonce+1, updatedVal.Nonce, "message must still be consumed (nonce advances)")
	})

	s.Run("pre-zurich: legacy behavior restores power", func() {
		exitedVal.Nonce = 10
		exitedVal.VotingPower = 0
		req.NoError(keeper.AddValidator(ctx, *exitedVal))
		contractCaller.Mock = mock.Mock{}

		msg, err := types.NewMsgStakeUpdate(exitedVal.Signer, exitedVal.ValId, newAmount, common.Hash{}.Bytes(), 0, 21, exitedVal.Nonce+1)
		req.NoError(err)

		ctxPreFork := ctx.WithBlockHeight(zurichHeight - 1)
		postHandler(ctxPreFork, msg, sidetxs.Vote_VOTE_YES)

		updatedVal, err := keeper.GetValidatorInfo(ctxPreFork, exitedVal.Signer)
		req.NoError(err)
		req.Equal(expectedPower.Int64(), updatedVal.VotingPower, "pre-Zurich legacy behavior restores power")
	})
}

// From the native staking fork a stake update gives the validator's Ethereum stake in wei, and its
// voting power comes from the stake on both chains. The fork applies by the height of the
// transaction, one below the height its post-handler runs at.
func (s *KeeperTestSuite) TestPostHandleMsgStakeUpdate_NativeStaking() {
	keeper, checkpointKeeper := s.stakeKeeper, s.checkpointKeeper
	ctx, req := s.ctx, s.Require()

	stakeSim.LoadRandomValidatorSet(req, 4, keeper, ctx, false, 0, 0)
	checkpointKeeper.EXPECT().GetAckCount(gomock.Any()).AnyTimes().Return(uint64(1), nil)

	valSet, err := keeper.GetValidatorSet(ctx)
	req.NoError(err)
	val := valSet.Validators[0]

	const forkHeight = 100
	helper.SetNativeStakingHeight(forkHeight)
	defer helper.SetNativeStakingHeight(0)

	blockNumber := uint64(30)
	update := func(height int64, amount math.Int) error {
		current, err := keeper.GetValidatorFromValID(ctx, val.ValId)
		req.NoError(err)
		blockNumber++
		msg, err := types.NewMsgStakeUpdate(val.Signer, val.ValId, amount, common.Hash{}.Bytes(), 0, blockNumber, current.Nonce+1)
		req.NoError(err)

		return s.sideMsgCfg.GetPostHandler(msg)(ctx.WithBlockHeight(height), msg, sidetxs.Vote_VOTE_YES)
	}
	stored := func() (types.Validator, types.ValidatorStake, bool) {
		validator, err := keeper.GetValidatorFromValID(ctx, val.ValId)
		req.NoError(err)
		stake, err := keeper.GetValidatorStake(ctx, val.ValId)
		req.NoError(err)
		stakes, err := keeper.GetValidatorStakes(ctx)
		req.NoError(err)

		return validator, stake, len(stakes) > 0
	}

	s.Run("transaction below the fork keeps the legacy behavior", func() {
		req.Error(update(forkHeight, tenthsOfPOL(5)), "less than one POL is refused before the fork")
		req.NoError(update(forkHeight, tenthsOfPOL(26)))

		validator, stake, hasRecord := stored()
		req.Equal(int64(2), validator.VotingPower)
		req.False(hasRecord, "no stake record is written before the fork")
		req.True(stake.Equal(types.ValidatorStakeFromVotingPower(val.ValId, 2)), "the record is derived from the voting power")
	})

	s.Run("transaction at the fork records the stake in wei", func() {
		req.NoError(update(forkHeight+1, tenthsOfPOL(36)))

		validator, stake, hasRecord := stored()
		req.Equal(int64(3), validator.VotingPower)
		req.True(hasRecord)
		req.Equal(tenthsOfPOL(36).String(), stake.EthereumStake.String())
	})

	s.Run("voting power counts the stake on both chains", func() {
		_, stake, _ := stored()
		stake.PolygonStake = tenthsOfPOL(6)
		stake.Migrated = tenthsOfPOL(20)
		stake.Landed = tenthsOfPOL(5)
		req.NoError(keeper.SetValidatorStake(ctx, stake))

		// 1.6 on Ethereum + 0.6 on Polygon + 1.5 in transit
		req.NoError(update(forkHeight+2, tenthsOfPOL(16)))

		validator, stake, _ := stored()
		req.Equal(int64(3), validator.VotingPower)
		req.Equal(tenthsOfPOL(16).String(), stake.EthereumStake.String())
		req.Equal(tenthsOfPOL(6).String(), stake.PolygonStake.String(), "an Ethereum event leaves the Polygon stake alone")
	})

	s.Run("a stake above the maximum is refused and its nonce is not consumed", func() {
		before, _, _ := stored()

		req.Error(update(forkHeight+2, types.MaxValidatorStake))

		validator, stake, _ := stored()
		req.Equal(before.Nonce, validator.Nonce)
		req.Equal(before.VotingPower, validator.VotingPower)
		req.Equal(tenthsOfPOL(16).String(), stake.EthereumStake.String())
	})

	s.Run("an exited validator keeps zero power while its stake is still recorded", func() {
		helper.SetZurichHardforkHeight(1)
		defer helper.SetZurichHardforkHeight(0)

		exited, _, _ := stored()
		exited.EndEpoch = 1
		exited.VotingPower = 0
		req.NoError(keeper.AddValidator(ctx, exited))

		req.NoError(update(forkHeight+2, tenthsOfPOL(50)))

		validator, stake, _ := stored()
		req.Zero(validator.VotingPower)
		req.Equal(exited.Nonce+1, validator.Nonce)
		req.Equal(tenthsOfPOL(50).String(), stake.EthereumStake.String())
	})
}

func (s *KeeperTestSuite) TestPostHandleMsgValidatorJoin_NativeStaking() {
	keeper := s.stakeKeeper
	ctx, req := s.ctx, s.Require()

	const forkHeight = 100
	helper.SetNativeStakingHeight(forkHeight)
	defer helper.SetNativeStakingHeight(0)

	amount := tenthsOfPOL(25)
	join := func(valID uint64, height int64) {
		pubKey := secp256k1.GenPrivKey().PubKey()
		msg, err := types.NewMsgValidatorJoin(pubKey.Address().String(), valID, 1, amount, pubKey, common.Hash{}.Bytes(), 0, 40+valID, 1)
		req.NoError(err)
		req.NoError(s.sideMsgCfg.GetPostHandler(msg)(ctx.WithBlockHeight(height), msg, sidetxs.Vote_VOTE_YES))

		validator, err := keeper.GetValidatorFromValID(ctx, valID)
		req.NoError(err)
		req.Equal(int64(2), validator.VotingPower)
	}

	pubKey := secp256k1.GenPrivKey().PubKey()
	tooSmall, err := types.NewMsgValidatorJoin(pubKey.Address().String(), 9, 1, tenthsOfPOL(5), pubKey, common.Hash{}.Bytes(), 0, 39, 1)
	req.NoError(err)
	req.Error(s.sideMsgCfg.GetPostHandler(tooSmall)(ctx.WithBlockHeight(forkHeight+1), tooSmall, sidetxs.Vote_VOTE_YES))

	join(1, forkHeight)
	stakes, err := keeper.GetValidatorStakes(ctx)
	req.NoError(err)
	req.Empty(stakes, "a join voted below the fork writes no stake record")

	join(2, forkHeight+1)
	stakes, err = keeper.GetValidatorStakes(ctx)
	req.NoError(err)
	req.Len(stakes, 1)
	req.Equal(uint64(2), stakes[0].ValId)
	req.Equal(amount.String(), stakes[0].EthereumStake.String())
}

func TestEventCheck(t *testing.T) {
	t.Parallel()

	eventLogs := []string{
		`{
		"type": "0x2",
		"root": "0x",
		"status": "0x1",
		"cumulativeGasUsed": "0x155957",
		"logsBloom": "0x20000000000000000000000000800008000000000000000000001000000000000200000040000000000000000000000000000000000020000000000000000000000000000000000000000000000000000000000000000000100000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000040000000000000000000000000000200001000000000000000000000000000000000000000000000000000000000002000000000000000000000000000000000010000000000000000000000000000000200000000000000004000000000",
		"logs": [
		  {
				"address": "0xa59c847bd5ac0172ff4fe912c5d29e5a71a7512b",
				"topics": [
				  "0x086044c0612a8c965d4cccd907f0d588e40ad68438bd4c1274cac60f4c3a9d1f",
				  "0x0000000000000000000000000000000000000000000000000000000000000013",
				  "0x00000000000000000000000072f93a2740e00112d5f2cef404c0aa16fae21fa4",
				  "0x0000000000000000000000003a5f70ac0551d5fae2b2379c6e558f6b7efa6a0d"
				],
				"data": "0x000000000000000000000000000000000000000000000000000000000000039400000000000000000000000000000000000000000000000000000000000000400000000000000000000000000000000000000000000000000000000000000040c8df79b1015f5bc235c9242bee499f2a5e25ad2c33b70561c2ba67118a00a1fe024dccfb65960ab91dfcd30b521fa1aa692b21ca251ec8063b2fc0a343a1b0bc",
				"blockNumber": "0x116fbce",
				"transactionHash": "0x496c8a0b022c3aa582f275f1f84424c679155b120fc09e7ec8051334e653ef64",
				"transactionIndex": "0x10",
				"blockHash": "0x1377ba799fa1f4d3924297f951e3a8095735334d1ff8099aae9467947164213f",
				"logIndex": "0x14",
				"removed": false
		  }
		],
		"transactionHash": "0x496c8a0b022c3aa582f275f1f84424c679155b120fc09e7ec8051334e653ef64",
		"contractAddress": "0x0000000000000000000000000000000000000000",
		"gasUsed": "0x75a65",
		"effectiveGasPrice": "0x20fb31dfe",
		"blockHash": "0x1377ba799fa1f4d3924297f951e3a8095735334d1ff8099aae9467947164213f",
		"blockNumber": "0x116fbce",
		"transactionIndex": "0x10"
	  }`,
		`{
		"type": "0x2",
		"root": "0x",
		"status": "0x1",
		"cumulativeGasUsed": "0x155957",
		"logsBloom": "0x20000000000000000000000000800008000000000000000000001000000000000200000040000000000000000000000000000000000020000000000000000000000000000000000000000000000000000000000000000000100000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000040000000000000000000000000000200001000000000000000000000000000000000000000000000000000000000002000000000000000000000000000000000010000000000000000000000000000000200000000000000004000000000",
		"logs": [
			{
				"address": "0xa59c847bd5ac0172ff4fe912c5d29e5a71a7512b",
				"topics": [
					"0x35af9eea1f0e7b300b0a14fae90139a072470e44daa3f14b5069bebbc1265bda",
					"0x0000000000000000000000000000000000000000000000000000000000000013",
					"0x00000000000000000000000072f93a2740e00112d5f2cef404c0aa16fae21fa4",
					"0x0000000000000000000000003a5f70ac0551d5fae2b2379c6e558f6b7efa6a0d"
				],
				"data": "0x000000000000000000000000000000000000000000000000000000000000039400000000000000000000000000000000000000000000000000000000000000400000000000000000000000000000000000000000000000000000000000000040c8df79b1015f5bc235c9242bee499f2a5e25ad2c33b70561c2ba67118a00a1fe024dccfb65960ab91dfcd30b521fa1aa692b21ca251ec8063b2fc0a343a1b0bc",
				"blockNumber": "0x116fbce",
				"transactionHash": "0x496c8a0b022c3aa582f275f1f84424c679155b120fc09e7ec8051334e653ef64",
				"transactionIndex": "0x10",
				"blockHash": "0x1377ba799fa1f4d3924297f951e3a8095735334d1ff8099aae9467947164213f",
				"logIndex": "0x14",
				"removed": false
			}
			],
			"transactionHash": "0x496c8a0b022c3aa582f275f1f84424c679155b120fc09e7ec8051334e653ef64",
			"contractAddress": "0x0000000000000000000000000000000000000000",
			"gasUsed": "0x75a65",
			"effectiveGasPrice": "0x20fb31dfe",
			"blockHash": "0x1377ba799fa1f4d3924297f951e3a8095735334d1ff8099aae9467947164213f",
			"blockNumber": "0x116fbce",
			"transactionIndex": "0x10"
		}`,
	}

	testCases := []struct {
		actualEventLog    string
		disguisedEventLog string
		decodeEventName   string
		expectedErr       error
	}{
		{
			actualEventLog:    eventLogs[1],
			disguisedEventLog: eventLogs[0],
			decodeEventName:   "DecodeValidatorStakeUpdateEvent",
			expectedErr:       errors.New("topic event mismatch"),
		},
		{
			actualEventLog:    eventLogs[0],
			disguisedEventLog: eventLogs[1],
			decodeEventName:   "DecodeSignerUpdateEvent",
			expectedErr:       errors.New("topic event mismatch"),
		},
	}

	receipt := ethTypes.Receipt{}

	for _, tc := range testCases {
		err := json.Unmarshal([]byte(tc.disguisedEventLog), &receipt)
		if err != nil {
			t.Error(err)
			return
		}

		err = decodeEvent(t, tc.decodeEventName, receipt)
		if err == nil {
			t.Error(err)
			return
		}

		assert.EqualError(t, err, tc.expectedErr.Error())

		err = json.Unmarshal([]byte(tc.actualEventLog), &receipt)
		if err != nil {
			t.Error(err)
			return
		}

		err = decodeEvent(t, tc.decodeEventName, receipt)
		if err != nil {
			t.Error(err)
			return
		}

		assert.NoError(t, err)
	}
}

func decodeEvent(t *testing.T, eventName string, receipt ethTypes.Receipt) error {
	t.Helper()

	var err error
	contractCaller, err := helper.NewContractCaller()
	if err != nil {
		t.Error("Error creating contract caller")
	}
	require.NotNil(t, contractCaller)

	switch eventName {
	case "DecodeNewHeaderBlockEvent":
		_, err = contractCaller.DecodeNewHeaderBlockEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeValidatorStakeUpdateEvent":
		_, err = contractCaller.DecodeValidatorStakeUpdateEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeSignerUpdateEvent":
		_, err = contractCaller.DecodeSignerUpdateEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeValidatorTopupFeesEvent":
		_, err = contractCaller.DecodeValidatorTopupFeesEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeValidatorJoinEvent":
		_, err = contractCaller.DecodeValidatorJoinEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeValidatorExitEvent":
		_, err = contractCaller.DecodeValidatorExitEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeStateSyncedEvent":
		_, err = contractCaller.DecodeStateSyncedEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeSlashedEvent":
		_, err = contractCaller.DecodeSlashedEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	case "DecodeUnJailedEvent":
		_, err = contractCaller.DecodeUnJailedEvent(receipt.Logs[0].Address.Hex(), &receipt, uint64(receipt.Logs[0].Index))

	default:
		return errors.New("unrecognized event")
	}

	return err
}
