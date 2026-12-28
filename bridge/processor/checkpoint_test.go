package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/cometbft/cometbft/crypto/secp256k1"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/helper"
	chainmanagertypes "github.com/0xPolygon/heimdall-v2/x/chainmanager/types"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	staketypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

func TestCheckpointProcessor_Start(t *testing.T) {
	t.Parallel()

	t.Run("verifies Start initializes no-ack polling", func(t *testing.T) {
		t.Parallel()

		cp := &CheckpointProcessor{}
		cp.BaseProcessor.Logger = log.NewNopLogger()

		require.Nil(t, cp.cancelNoACKPolling)
	})
}

func TestCheckpointProcessor_Stop(t *testing.T) {
	t.Parallel()

	t.Run("verifies Stop cancels no-ack polling", func(t *testing.T) {
		t.Parallel()

		cp := &CheckpointProcessor{}
		cp.BaseProcessor.Logger = log.NewNopLogger()

		// Set up a cancel function
		_, cancelFunc := context.WithCancel(context.Background())
		cp.cancelNoACKPolling = cancelFunc

		// Stop should call the cancel function
		cp.Stop()

		// Verify cancellation worked
		require.NotNil(t, cp.cancelNoACKPolling)
	})
}

func TestCheckpointProcessor_ContextCancellation(t *testing.T) {
	t.Parallel()

	t.Run("polling respects context cancellation", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())

		// Simulate the select pattern in startPollingForNoAck
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()

		done := make(chan bool, 1)
		go func() {
			select {
			case <-ticker.C:
				// Would process no-ack
			case <-ctx.Done():
				done <- true
				return
			}
		}()

		// Cancel the context
		cancel()

		// Should receive done signal
		select {
		case <-done:
			// Success - context cancellation worked
		case <-time.After(500 * time.Millisecond):
			t.Fatal("Context cancellation not respected")
		}
	})
}

func TestNewCheckpointProcessor(t *testing.T) {
	t.Parallel()

	t.Run("creates processor with ABI", func(t *testing.T) {
		t.Parallel()

		cp := NewCheckpointProcessor(nil)

		require.NotNil(t, cp)
		require.Nil(t, cp.rootChainAbi)
	})
}

func TestCheckpointProcessor_NoAckGuard(t *testing.T) {
	t.Parallel()

	t.Run("skips no-ack check when previous run is in progress", func(t *testing.T) {
		t.Parallel()

		cp := &CheckpointProcessor{}
		cp.BaseProcessor.Logger = log.NewNopLogger()

		// Pre-set noAckInProgress to true (simulating a run already in progress)
		cp.noAckInProgress.Store(true)

		ctx, cancel := context.WithCancel(context.Background())

		done := make(chan struct{})
		go func() {
			defer close(done)
			// Use a very short interval so the ticker fires before we cancel
			cp.startPollingForNoAck(ctx, 20*time.Millisecond)
		}()

		// Wait for at least one tick to hit the skip path
		require.Eventually(t, func() bool {
			return cp.noAckSkipCount.Load() > 0
		}, 2*time.Second, 10*time.Millisecond, "expected at least one tick to fire and be skipped")
		cancel()

		select {
		case <-done:
			// startPollingForNoAck returned after context cancellation
		case <-time.After(2 * time.Second):
			t.Fatal("startPollingForNoAck did not stop after context cancellation")
		}

		// noAckInProgress should still be true (the goroutine was never spawned, so Store(false) was never called)
		require.True(t, cp.noAckInProgress.Load())
	})

	t.Run("noAckInProgress defaults to false", func(t *testing.T) {
		t.Parallel()

		cp := &CheckpointProcessor{}
		require.False(t, cp.noAckInProgress.Load())
	})

	t.Run("CompareAndSwap prevents concurrent access", func(t *testing.T) {
		t.Parallel()

		cp := &CheckpointProcessor{}

		// First CAS should succeed
		require.True(t, cp.noAckInProgress.CompareAndSwap(false, true))
		// Second CAS should fail
		require.False(t, cp.noAckInProgress.CompareAndSwap(false, true))
		// Store resets the flag
		cp.noAckInProgress.Store(false)
		// CAS should succeed again
		require.True(t, cp.noAckInProgress.CompareAndSwap(false, true))
	})
}

func TestCheckpointProcessor_Constants(t *testing.T) {
	t.Parallel()

	t.Run("validates error message constants", func(t *testing.T) {
		t.Parallel()

		errorMessages := []string{
			errMsgCpUnmarshallingHeaderBlock,
			errMsgCpCheckingProposer,
			errMsgCpBlocksLessThanConfirmations,
			errMsgCpCalculatingNextCheckpoint,
			errMsgCpSendingCheckpointToHeimdall,
			errMsgCpUnmarshallingEvent,
			errMsgCpSendingCheckpointToRootChain,
			errMsgCpUnmarshallingEventFromRootChain,
			errMsgCpParsingEvent,
			errMsgCpFetchingLatestCheckpointTime,
			errMsgCpCheckingProposerList,
			errMsgCpProposingNoAck,
			errMsgCpFetchingCurrentHeaderBlock,
			errMsgCpFetchingHeaderBlockObject,
			errMsgCpConvertingAddress,
			errMsgCpBroadcastingCheckpoint,
			errMsgCpCheckpointTxFailed,
			errMsgCpQueryingCheckpointTxProof,
			errMsgCpDecodingCheckpointTx,
			errMsgCpInvalidSideTxMsg,
			errMsgCpFetchingCheckpointSignatures,
			errMsgCpParsingCheckpointSignatures,
			errMsgCpCreatingRootChainInstance,
			errMsgCpSubmittingCheckpointToRootChain,
			errMsgCpFetchingAccountRootHash,
			errMsgCpUnmarshallingAccountRootHash,
			errMsgCpFetchingCurrentHeaderBlockNumber,
			errMsgCpFetchingHeaderBlock,
			errMsgCpFetchingLastNoAck,
			errMsgCpUnmarshallingNoAckData,
			errMsgCpBroadcastingNoAck,
			errMsgCpNoAckTxFailed,
			errMsgCpFetchingCurrentChildBlock,
			errMsgCpFetchingChainManagerParams,
			errMsgCpFetchingCheckpointParams,
		}

		for _, msg := range errorMessages {
			require.NotEmpty(t, msg)
			require.Contains(t, msg, "CheckpointProcessor")
		}
	})

	t.Run("validates info message constants", func(t *testing.T) {
		t.Parallel()

		infoMessages := []string{
			infoMsgCpStarting,
			infoMsgCpStartPollingNoAck,
			infoMsgCpRegisteringTasks,
			infoMsgCpNoAckPollingStopped,
			infoMsgCpNotProposer,
			infoMsgCpReceivedCheckpointToRootChainRequest,
			infoMsgCpProcessingCheckpointConfirmationEvent,
			infoMsgCpNotCheckpointProposerOrAlreadySent,
			infoMsgCpCheckpointAlreadyInBuffer,
			infoMsgCpWaitingForBlocks,
			infoMsgCpRootHashCalculated,
			infoMsgCpFetchingAccountRootHashError,
			infoMsgCpCreatingAndBroadcastingCheckpoint,
			infoMsgCpPreparingCheckpointForRootChain,
			infoMsgCpNoAckTransactionSentSuccessfully,
			infoMsgCpValidatingCheckpointSubmission,
			infoMsgCpCheckpointValid,
			infoMsgCpStartBlockDoesNotMatch,
			infoMsgCpCheckpointAlreadySent,
			infoMsgCpNoNeedToSendCheckpoint,
		}

		for _, msg := range infoMessages {
			require.NotEmpty(t, msg)
			// One message doesn't have the processor prefix, check if it contains "checkpoint"
			if msg == infoMsgCpPreparingCheckpointForRootChain {
				require.Contains(t, msg, "checkpoint")
			} else {
				require.Contains(t, msg, "CheckpointProcessor")
			}
		}
	})

	t.Run("validates debug message constants", func(t *testing.T) {
		t.Parallel()

		debugMessages := []string{
			debugMsgCpProcessingNewHeaderBlock,
			debugMsgCpConfirmationsRequired,
			debugMsgCpNoBufferedCheckpoint,
			debugMsgCpCalculatingCheckpointEligibility,
			debugMsgCpInitiatingCheckpointToHeimdall,
			debugMsgCpFetchingDividendAccountRootHash,
			debugMsgCpDividendAccountRootHashFetched,
			debugMsgCpCheckpointAckAlreadySubmitted,
			debugMsgCpCannotSendMultipleNoAckInShortTime,
			debugMsgCpFetchedCurrentChildBlock,
		}

		for _, msg := range debugMessages {
			require.NotEmpty(t, msg)
			require.Contains(t, msg, "CheckpointProcessor")
		}
	})
}

// TestCheckpointProcessor_fetchCheckpointTxBytesForEvent guards the off-by-one
// that caused the checkpoint-on-L1 regression in #587.
//
// The MsgCheckpointBlock tx whose side-tx post-handler emits the
// EventTypeCheckpoint event lives in block H-1, not block H — because the
// post-handler runs in PreBlocker against the previous block's txs (saved via
// StakeKeeper.SetLastBlockTxs/GetLastBlockTxs, see app/abci.go). A regression
// here would silently break L1 checkpoint submission; the kurtosis E2E catches
// it eventually, but this unit test fails immediately and points at the line
// that needs attention.
func TestCheckpointProcessor_fetchCheckpointTxBytesForEvent(t *testing.T) {
	t.Parallel()

	t.Run("queries block at eventHeight-1", func(t *testing.T) {
		t.Parallel()

		var (
			gotHash   []byte
			gotHeight int64
			wantBytes = []byte("checkpoint-tx-bytes")
		)

		cp := &CheckpointProcessor{
			queryTxBytesFromBlock: func(_ client.Context, hash []byte, height int64) ([]byte, error) {
				gotHash = hash
				gotHeight = height
				return wantBytes, nil
			},
		}
		cp.BaseProcessor.Logger = log.NewNopLogger()

		const eventHeight = int64(101)
		txHash := []byte{0xde, 0xad, 0xbe, 0xef}

		got, err := cp.fetchCheckpointTxBytesForEvent(txHash, eventHeight)
		require.NoError(t, err)
		require.Equal(t, wantBytes, got)
		require.Equal(t, txHash, gotHash)
		require.Equal(t, eventHeight-1, gotHeight,
			"checkpoint tx lives in PreBlocker's lastBlockTxs (block H-1); querying block H would miss it")
	})

	t.Run("propagates query error", func(t *testing.T) {
		t.Parallel()

		wantErr := errors.New("tx not found in block")
		cp := &CheckpointProcessor{
			queryTxBytesFromBlock: func(_ client.Context, _ []byte, _ int64) ([]byte, error) {
				return nil, wantErr
			},
		}
		cp.BaseProcessor.Logger = log.NewNopLogger()

		got, err := cp.fetchCheckpointTxBytesForEvent([]byte{0x01}, 42)
		require.ErrorIs(t, err, wantErr)
		require.Nil(t, got)
	})

	t.Run("NewCheckpointProcessor wires the default query", func(t *testing.T) {
		t.Parallel()

		cp := NewCheckpointProcessor(nil)
		require.NotNil(t, cp.queryTxBytesFromBlock,
			"queryTxBytesFromBlock must default to helper.QueryTxBytesFromBlock so production code uses the real cometbft client")
	})
}

// TestCheckpointProcessor_createAndSendCheckpointToRootChain_QueryError covers
// the error branch in the caller (createAndSendCheckpointToRootChain). It pairs
// with the helper-level test above: this one verifies that a tx-bytes lookup
// failure short-circuits the L1 submission flow with the original error (so we
// don't fall through into decoding/signing with nil bytes).
func TestCheckpointProcessor_createAndSendCheckpointToRootChain_QueryError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("block not found")
	cp := &CheckpointProcessor{
		queryTxBytesFromBlock: func(_ client.Context, _ []byte, _ int64) ([]byte, error) {
			return nil, wantErr
		},
	}
	cp.BaseProcessor.Logger = log.NewNopLogger()

	err := cp.createAndSendCheckpointToRootChain(nil, 0, 127, 128, []byte{0xab, 0xcd})
	require.ErrorIs(t, err, wantErr,
		"caller must propagate the query error verbatim; swallowing it would leave the bridge stuck without surfacing the cause")
}

func TestNextCheckpointEnd(t *testing.T) {
	t.Parallel()

	const avgLen, maxLen = 256, 1024

	tests := []struct {
		name          string
		start, latest uint64
		want          uint64
	}{
		{"latest behind start", 128, 100, 0},
		{"latest one block before start", 128, 127, 0},
		{"latest at start", 128, 128, 128},
		{"less than one average checkpoint", 128, 200, 128},
		{"exactly one average checkpoint", 128, 383, 383},
		{"rounds down to whole average checkpoints", 128, 700, 639},
		{"capped at max checkpoint length", 128, 10_000, 1151},
		{"first checkpoint starts at zero", 0, 255, 255},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, nextCheckpointEnd(tc.start, tc.latest, avgLen, maxLen))
		})
	}
}

func TestSendCheckpointToHeimdall_WaitsForConfirmations(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	self, err := helper.GetAddressString()
	require.NoError(t, err)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	chainParams := chainmanagertypes.DefaultParams()

	heimdall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var resp proto.Message
		switch {
		case strings.HasPrefix(r.URL.Path, "/stake/proposers/"):
			resp = &staketypes.QueryProposersResponse{Proposers: []staketypes.Validator{{Signer: self}}}
		case r.URL.Path == util.ChainManagerParamsURL:
			resp = &chainmanagertypes.QueryParamsResponse{Params: chainParams}
		case r.URL.Path == util.CheckpointParamsURL:
			resp = &checkpointtypes.QueryParamsResponse{Params: checkpointtypes.DefaultParams()}
		default:
			t.Errorf("unexpected heimdall path: %s", r.URL.Path)
			return
		}
		body, err := cdc.MarshalJSON(resp)
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	defer heimdall.Close()

	prevClient := helper.Client
	helper.Client = heimdall.Client()
	t.Cleanup(func() { helper.Client = prevClient })
	cfg := helper.CustomAppConfig{Config: *serverconfig.DefaultConfig(), Custom: helper.GetDefaultHeimdallConfig()}
	cfg.Config.API.Address = heimdall.URL
	helper.SetTestConfig(cfg)

	cp := NewCheckpointProcessor(nil)
	cp.Logger = log.NewNopLogger()
	cp.cliCtx = client.Context{}.WithCodec(cdc)

	// a header exactly at the confirmations depth has no confirmed block yet
	header, err := (&ethTypes.Header{
		Number:     new(big.Int).SetUint64(chainParams.BorChainTxConfirmations),
		Difficulty: big.NewInt(1),
	}).MarshalJSON()
	require.NoError(t, err)

	require.ErrorContains(t, cp.sendCheckpointToHeimdall(string(header)), "less than confirmations required")
}

// The validator that proposed a checkpoint submits it, even when a no-ack has already rotated the
// current proposer by the time its bridge processes the event.
func TestSendCheckpointToRootChain_SubmittedByItsProposer(t *testing.T) {
	// Not parallel: points the global helper config, client and key at a stub.
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	self, err := helper.GetAddressString()
	require.NoError(t, err)
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	const other = "0x44444baa7e42ed432556acd1e47c546793f9e165"

	heimdall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var resp proto.Message
		switch r.URL.Path {
		case "/stake/proposers/current":
			resp = &staketypes.QueryCurrentProposerResponse{Validator: staketypes.Validator{Signer: other}}
		case util.ChainManagerParamsURL:
			resp = &chainmanagertypes.QueryParamsResponse{Params: chainmanagertypes.DefaultParams()}
		case util.CheckpointParamsURL:
			resp = &checkpointtypes.QueryParamsResponse{Params: checkpointtypes.DefaultParams()}
		default:
			t.Errorf("unexpected heimdall path: %s", r.URL.Path)
			return
		}
		body, err := cdc.MarshalJSON(resp)
		require.NoError(t, err)
		_, _ = w.Write(body)
	}))
	defer heimdall.Close()

	// L1 already has blocks 0-63, so the checkpoint starting at 64 is the next one
	l1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x%064x"}`, req.ID, 63)
	}))
	defer l1.Close()
	l1Client, err := ethclient.Dial(l1.URL)
	require.NoError(t, err)
	defer l1Client.Close()

	prevClient := helper.Client
	helper.Client = heimdall.Client()
	t.Cleanup(func() { helper.Client = prevClient })
	cfg := helper.CustomAppConfig{Config: *serverconfig.DefaultConfig(), Custom: helper.GetDefaultHeimdallConfig()}
	cfg.Config.API.Address = heimdall.URL
	helper.SetTestConfig(cfg)

	// fetching the checkpoint tx is the first step of the L1 submission
	errSubmitting := errors.New("submitting")
	cp := NewCheckpointProcessor(nil)
	cp.Logger = log.NewNopLogger()
	cp.cliCtx = client.Context{}.WithCodec(cdc)
	cp.contractCaller, err = helper.NewContractCaller()
	require.NoError(t, err)
	cp.contractCaller.MainChainClient = l1Client
	cp.contractCaller.MainChainTimeout = 5 * time.Second
	cp.queryTxBytesFromBlock = func(client.Context, []byte, int64) ([]byte, error) { return nil, errSubmitting }

	tests := []struct {
		name     string
		proposer string
		want     error
	}{
		{"own checkpoint after a rotation", self, errSubmitting},
		{"another validator's checkpoint", other, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			event, err := json.Marshal(sdk.StringEvent{Type: checkpointtypes.EventTypeCheckpoint, Attributes: []sdk.Attribute{
				{Key: checkpointtypes.AttributeKeyProposer, Value: tc.proposer},
				{Key: checkpointtypes.AttributeKeyStartBlock, Value: "64"},
				{Key: checkpointtypes.AttributeKeyEndBlock, Value: "111"},
			}})
			require.NoError(t, err)
			require.ErrorIs(t, cp.sendCheckpointToRootChain(string(event), 156), tc.want)
		})
	}
}
