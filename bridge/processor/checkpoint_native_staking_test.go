package processor

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cosmossdk.io/log"
	"github.com/cometbft/cometbft/crypto/secp256k1"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/helper"
	"github.com/0xPolygon/heimdall-v2/helper/mocks"
	checkpointtypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
	staketypes "github.com/0xPolygon/heimdall-v2/x/stake/types"
)

func TestCheckpointSubmission(t *testing.T) {
	// Not parallel: points the global helper config and client at a stub.
	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	fields := bytes.Repeat([]byte{0xaa}, 192)
	signData := append(bytes.Clone(fields), bytes.Repeat([]byte{0x11}, 32)...)
	signed, err := cdc.MarshalJSON(&checkpointtypes.QuerySignedCheckpointsResponse{
		SignedCheckpoints: []checkpointtypes.SignedCheckpoint{{SignData: signData}},
	})
	require.NoError(t, err)

	var status int
	var body []byte
	cp := newStubbedCheckpointProcessor(t, cdc, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, util.SignedCheckpointsURL, r.URL.Path)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	})
	t.Cleanup(func() { helper.SetLegacyRootChain(false) })

	status, body = http.StatusOK, signed
	signedData, calldata, err := cp.checkpointSubmission(fields)
	require.NoError(t, err)
	require.Equal(t, signData, signedData)
	require.Equal(t, append(bytes.Clone(signData), staketypes.StakeList{}.Encode()...), calldata)

	helper.SetLegacyRootChain(true)
	signedData, calldata, err = cp.checkpointSubmission(fields)
	require.NoError(t, err)
	require.Equal(t, signData, signedData)
	require.Equal(t, signData, calldata)

	// a checkpoint Heimdall marked short is not submitted
	short, err := cdc.MarshalJSON(&checkpointtypes.QuerySignedCheckpointsResponse{
		SignedCheckpoints: []checkpointtypes.SignedCheckpoint{{SignData: signData, Short: true}},
	})
	require.NoError(t, err)
	status, body = http.StatusOK, short
	signedData, calldata, err = cp.checkpointSubmission(fields)
	require.ErrorIs(t, err, errCheckpointShort)
	require.Nil(t, signedData)
	require.Nil(t, calldata)

	// nothing is submitted on a guess of what was signed
	status, body = http.StatusOK, []byte("{")
	signedData, calldata, err = cp.checkpointSubmission(fields)
	require.Error(t, err)
	require.Nil(t, signedData)
	require.Nil(t, calldata)

	// Heimdall cannot be reached
	helper.Client = &http.Client{Transport: failingTransport{}}
	signedData, calldata, err = cp.checkpointSubmission(fields)
	require.ErrorIs(t, err, errHeimdallUnreachable)
	require.Nil(t, signedData)
	require.Nil(t, calldata)
}

var errHeimdallUnreachable = errors.New("heimdall unreachable")

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errHeimdallUnreachable
}

// newStubbedCheckpointProcessor returns a checkpoint processor whose Heimdall REST API is handler.
// It points the global helper config and client at the stub, so its tests cannot run in parallel.
func newStubbedCheckpointProcessor(t *testing.T, cdc codec.Codec, handler http.HandlerFunc) *CheckpointProcessor {
	t.Helper()

	heimdall := httptest.NewServer(handler)
	t.Cleanup(heimdall.Close)

	prevClient := helper.Client
	helper.Client = heimdall.Client()
	t.Cleanup(func() { helper.Client = prevClient })
	cfg := helper.CustomAppConfig{Config: *serverconfig.DefaultConfig(), Custom: helper.GetDefaultHeimdallConfig()}
	cfg.Config.API.Address = heimdall.URL
	helper.SetTestConfig(cfg)

	cp := NewCheckpointProcessor(nil)
	cp.Logger = log.NewNopLogger()
	cp.cliCtx = client.Context{}.WithCodec(cdc)

	return cp
}

func TestBridgePolygonRewards(t *testing.T) {
	// Not parallel: sets the global helper key and addresses.
	helper.SetTestPrivPubKey(secp256k1.GenPrivKey())
	self := common.BytesToAddress(helper.GetAddress())
	stakeManager := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	prevHub := helper.GetEventsHubAddress()
	t.Cleanup(func() {
		helper.SetEventsHubAddress(prevHub)
		helper.SetLegacyRootChain(false)
	})

	var logged bytes.Buffer
	cp := &CheckpointProcessor{}
	cp.Logger = log.NewLogger(&logged)

	run := func(hub string, legacy bool, proposer common.Address, calls int, callErr error) {
		t.Helper()
		logged.Reset()
		helper.SetEventsHubAddress(hub)
		helper.SetLegacyRootChain(legacy)

		caller := mocks.NewIContractCaller(t)
		if calls > 0 {
			caller.On("BridgePolygonRewards", mock.Anything, stakeManager).Return(callErr).Once()
		}
		cp.bridgePolygonRewards(context.Background(), caller, stakeManager.Hex(), proposer)
		caller.AssertNumberOfCalls(t, "BridgePolygonRewards", calls)
		require.Equal(t, callErr != nil, strings.Contains(logged.String(), "Polygon rewards not bridged"))
	}

	const hub = "0x00000000000000000000000000000000000000bb"
	run(hub, false, self, 1, nil)
	// a failed call is left for the next accepted checkpoint
	run(hub, false, self, 1, errors.New("nothing to bridge"))
	// only the proposer makes the call, and only against upgraded contracts
	run(hub, false, common.HexToAddress("0x01"), 0, nil)
	run("", false, self, 0, nil)
	run(hub, true, self, 0, nil)
}

// When a checkpoint is signed, the proposer's bridge does not send it to Ethereum if Heimdall
// marked it short: the task ends, and Ethereum, for which this processor has no client, is not
// asked.
func TestShortCheckpointIsNotSubmitted(t *testing.T) {
	// Not parallel: points the global helper config and client at a stub.
	registry := codectypes.NewInterfaceRegistry()
	checkpointtypes.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)

	msg := checkpointtypes.NewMsgCheckpointBlock("0x00000000000000000000000000000000000000f1", 0, 127, bytes.Repeat([]byte{0x22}, 32), bytes.Repeat([]byte{0x33}, 32), "137")
	anyMsg, err := codectypes.NewAnyWithValue(msg)
	require.NoError(t, err)
	body, err := cdc.Marshal(&txtypes.TxBody{Messages: []*codectypes.Any{anyMsg}})
	require.NoError(t, err)
	authInfo, err := cdc.Marshal(&txtypes.AuthInfo{Fee: &txtypes.Fee{}})
	require.NoError(t, err)
	txBytes, err := cdc.Marshal(&txtypes.TxRaw{BodyBytes: body, AuthInfoBytes: authInfo})
	require.NoError(t, err)

	signData := append(msg.GetSideSignBytes(), bytes.Repeat([]byte{0x11}, 32)...)
	var logs bytes.Buffer
	cp := newStubbedCheckpointProcessor(t, cdc, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, util.SignedCheckpointsURL, r.URL.Path)
		signed, err := cdc.MarshalJSON(&checkpointtypes.QuerySignedCheckpointsResponse{
			SignedCheckpoints: []checkpointtypes.SignedCheckpoint{{SignData: signData, Short: true}},
		})
		require.NoError(t, err)
		_, _ = w.Write(signed)
	})
	cp.Logger = log.NewLogger(&logs, log.ColorOption(false))
	cp.queryTxBytesFromBlock = func(client.Context, []byte, int64) ([]byte, error) { return txBytes, nil }

	require.NoError(t, cp.createAndSendCheckpointToRootChain(nil, 0, 127, 128, []byte{0xab, 0xcd}))
	require.Contains(t, logs.String(), infoMsgCpNotSubmittingShort)
}
