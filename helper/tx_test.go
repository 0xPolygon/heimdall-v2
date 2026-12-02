package helper

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cometbft/cometbft/crypto/secp256k1"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockEthClient implements EthClient interface for testing.
type mockEthClient struct {
	blockByNumberFn    func(ctx context.Context, number *big.Int) (*types.Block, error)
	suggestGasTipCapFn func(ctx context.Context) (*big.Int, error)
	pendingNonceAtFn   func(ctx context.Context, account common.Address) (uint64, error)
	estimateGasFn      func(ctx context.Context, call ethereum.CallMsg) (uint64, error)
	chainIDFn          func(ctx context.Context) (*big.Int, error)
}

func (m *mockEthClient) BlockByNumber(ctx context.Context, number *big.Int) (*types.Block, error) {
	if m.blockByNumberFn != nil {
		return m.blockByNumberFn(ctx, number)
	}
	return nil, errors.New("not implemented")
}

func (m *mockEthClient) SuggestGasTipCap(ctx context.Context) (*big.Int, error) {
	if m.suggestGasTipCapFn != nil {
		return m.suggestGasTipCapFn(ctx)
	}
	return nil, errors.New("not implemented")
}

func (m *mockEthClient) PendingNonceAt(ctx context.Context, account common.Address) (uint64, error) {
	if m.pendingNonceAtFn != nil {
		return m.pendingNonceAtFn(ctx, account)
	}
	return 0, errors.New("not implemented")
}

func (m *mockEthClient) EstimateGas(ctx context.Context, call ethereum.CallMsg) (uint64, error) {
	if m.estimateGasFn != nil {
		return m.estimateGasFn(ctx, call)
	}
	return 0, errors.New("not implemented")
}

func (m *mockEthClient) ChainID(ctx context.Context) (*big.Int, error) {
	if m.chainIDFn != nil {
		return m.chainIDFn(ctx)
	}
	return nil, errors.New("not implemented")
}

// mockClientParams holds parameters for creating a mock client.
type mockClientParams struct {
	blockNumber  int64
	baseFee      *big.Int
	suggestedTip *big.Int
	nonce        uint64
	gasLimit     uint64
	chainID      int64
}

// setupMockClient creates a mock client with the specified parameters.
func setupMockClient(params mockClientParams) *mockEthClient {
	return &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			return types.NewBlockWithHeader(
				&types.Header{
					Number:  big.NewInt(params.blockNumber),
					BaseFee: params.baseFee,
				},
			), nil
		},
		suggestGasTipCapFn: func(ctx context.Context) (*big.Int, error) {
			return params.suggestedTip, nil
		},
		pendingNonceAtFn: func(ctx context.Context, account common.Address) (uint64, error) {
			return params.nonce, nil
		},
		estimateGasFn: func(ctx context.Context, call ethereum.CallMsg) (uint64, error) {
			return params.gasLimit, nil
		},
		chainIDFn: func(ctx context.Context) (*big.Int, error) {
			return big.NewInt(params.chainID), nil
		},
	}
}

func TestGenerateAuthObj_NormalEIP1559Flow(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	baseFee := big.NewInt(20000000000)     // 20 Gwei
	suggestedTip := big.NewInt(1000000000) // 1 Gwei

	mockClient := setupMockClient(mockClientParams{
		blockNumber:  1000,
		baseFee:      baseFee,
		suggestedTip: suggestedTip,
		nonce:        5,
		gasLimit:     21000,
		chainID:      1,
	})

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)
	require.NoError(t, err)
	require.NotNil(t, auth)

	// Verify EIP-1559 fields are set.
	assert.NotNil(t, auth.GasFeeCap, "GasFeeCap should be set")
	assert.NotNil(t, auth.GasTipCap, "GasTipCap should be set")
	assert.Nil(t, auth.GasPrice, "GasPrice should be nil for EIP-1559")

	// Verify gas fee cap calculation: (baseFee * 2) + tipCap = (20 * 2) + 1 = 41 Gwei.
	expectedFeeCap := new(big.Int).Mul(baseFee, big.NewInt(2))
	expectedFeeCap.Add(expectedFeeCap, suggestedTip)
	assert.Equal(t, expectedFeeCap, auth.GasFeeCap, "GasFeeCap should be (baseFee * 2) + tipCap")

	// Verify tip cap is the suggested tip (since it's below config max).
	assert.Equal(t, suggestedTip, auth.GasTipCap, "GasTipCap should be the suggested tip")

	// Verify other fields.
	assert.Equal(t, uint64(21000), auth.GasLimit, "GasLimit should match estimated gas")
	assert.Equal(t, big.NewInt(5), auth.Nonce, "Nonce should match pending nonce")
}

func TestGenerateAuthObj_BaseFeeNil(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	mockClient := &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			// Return a block with nil baseFee (pre-EIP-1559 chain).
			return types.NewBlockWithHeader(
				&types.Header{
					Number:  big.NewInt(1000),
					BaseFee: nil,
				},
			), nil
		},
	}

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)

	assert.Error(t, err, "Should return error when baseFee is nil")
	assert.Nil(t, auth, "Auth should be nil when baseFee is nil")
	assert.Contains(t, err.Error(), "baseFee is nil", "Error message should mention baseFee")
}

func TestGenerateAuthObj_FeeCapExceedsConfiguredMaximum(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	// Set a very high base fee that will cause calculated fee cap to exceed config.
	baseFee := big.NewInt(300000000000)    // 300 Gwei - this will result in 600+ Gwei fee cap
	suggestedTip := big.NewInt(1000000000) // 1 Gwei

	mockClient := setupMockClient(mockClientParams{
		blockNumber:  1000,
		baseFee:      baseFee,
		suggestedTip: suggestedTip,
		nonce:        5,
		gasLimit:     21000,
		chainID:      1,
	})

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)
	require.NoError(t, err)
	require.NotNil(t, auth)

	// The calculated fee cap would be (300 * 2) + 1 = 601 Gwei.
	// But it should be capped to the configured maximum (500 Gwei = DefaultMainChainGasFeeCap).
	configuredMax := big.NewInt(DefaultMainChainGasFeeCap)
	assert.Equal(t, configuredMax, auth.GasFeeCap, "GasFeeCap should be capped to configured maximum")
}

func TestGenerateAuthObj_TipCapExceedsConfiguredMaximum(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	baseFee := big.NewInt(20000000000)      // 20 Gwei
	suggestedTip := big.NewInt(50000000000) // 50 Gwei - exceeds configured max (10 Gwei)

	mockClient := setupMockClient(mockClientParams{
		blockNumber:  1000,
		baseFee:      baseFee,
		suggestedTip: suggestedTip,
		nonce:        5,
		gasLimit:     21000,
		chainID:      1,
	})

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)
	require.NoError(t, err)
	require.NotNil(t, auth)

	// Tip cap should be capped to configured maximum (10 Gwei = DefaultMainChainGasTipCap).
	configuredTipMax := big.NewInt(DefaultMainChainGasTipCap)
	assert.Equal(t, configuredTipMax, auth.GasTipCap, "GasTipCap should be capped to configured maximum")

	// Fee cap should be (baseFee * 2) + configuredTipMax = (20 * 2) + 10 = 50 Gwei.
	expectedFeeCap := new(big.Int).Mul(baseFee, big.NewInt(2))
	expectedFeeCap.Add(expectedFeeCap, configuredTipMax)
	assert.Equal(t, expectedFeeCap, auth.GasFeeCap, "GasFeeCap should use capped tip")
}

func TestGenerateAuthObj_TipCapExceedsFeeCap(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	// Edge case: a very high base fee causes the fee cap to be clamped,
	// but the tip cap is still below the fee cap before clamping.
	// After fee cap clamping, the tip might exceed the fee cap.
	baseFee := big.NewInt(250000000000)    // 250 Gwei
	suggestedTip := big.NewInt(5000000000) // 5 Gwei (below config max of 10 Gwei)

	mockClient := setupMockClient(mockClientParams{
		blockNumber:  1000,
		baseFee:      baseFee,
		suggestedTip: suggestedTip,
		nonce:        5,
		gasLimit:     21000,
		chainID:      1,
	})

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)
	require.NoError(t, err)
	require.NotNil(t, auth)

	// Calculated fee cap would be (250 * 2) + 5 = 505 Gwei, capped to 500 Gwei.
	// Tip cap (5 Gwei) should not exceed fee cap (500 Gwei) - this case is fine

	// Tip cap should never exceed fee cap.
	assert.True(t, auth.GasTipCap.Cmp(auth.GasFeeCap) <= 0,
		"GasTipCap (%s) should not exceed GasFeeCap (%s)", auth.GasTipCap, auth.GasFeeCap)
}

func TestGenerateAuthObj_BlockByNumberError(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	mockClient := &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			return nil, errors.New("RPC error: failed to fetch block")
		},
	}

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)

	assert.Error(t, err, "Should return error when BlockByNumber fails")
	assert.Nil(t, auth, "Auth should be nil when BlockByNumber fails")
}

func TestGenerateAuthObj_SuggestGasTipCapError(t *testing.T) {
	// Not t.Parallel(): InitTestHeimdallConfig mutates package-level globals
	// (conf, privKeyObject, pubKeyObject). Running these in parallel races
	// with each other and with other tests that read the same globals.
	InitTestHeimdallConfig("")

	baseFee := big.NewInt(20000000000) // 20 Gwei

	mockClient := &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			return types.NewBlockWithHeader(
				&types.Header{
					Number:  big.NewInt(1000),
					BaseFee: baseFee,
				},
			), nil
		},
		suggestGasTipCapFn: func(ctx context.Context) (*big.Int, error) {
			return nil, errors.New("RPC error: failed to suggest gas tip cap")
		},
	}

	address := common.HexToAddress("0x0000000000000000000000000000000000000000")
	data := []byte("test data")

	auth, err := generateAuthObjWithClient(context.Background(), time.Second, mockClient, address, data)

	assert.Error(t, err, "Should return error when SuggestGasTipCap fails")
	assert.Nil(t, auth, "Auth should be nil when SuggestGasTipCap fails")
}

func TestGenerateAuthObj_PropagatesCallerCancellation(t *testing.T) {
	InitTestHeimdallConfig("")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	mockClient := &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	auth, err := generateAuthObjWithClient(ctx, time.Hour, mockClient, common.Address{}, nil)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, auth)
}

func TestGenerateAuthObj_AppliesPerRPCTimeout(t *testing.T) {
	InitTestHeimdallConfig("")

	mockClient := &mockEthClient{
		blockByNumberFn: func(ctx context.Context, number *big.Int) (*types.Block, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}

	start := time.Now()
	auth, err := generateAuthObjWithClient(context.Background(), 10*time.Millisecond, mockClient, common.Address{}, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, auth)
	require.Less(t, time.Since(start), time.Second)
}

// polygonRewardsStub is a mockEthClient that can also send a transaction.
type polygonRewardsStub struct {
	*mockEthClient
	bind.ContractTransactor
	sent    []*types.Transaction
	sendErr error
}

func (s *polygonRewardsStub) PendingNonceAt(ctx context.Context, account common.Address) (uint64, error) {
	return s.mockEthClient.PendingNonceAt(ctx, account)
}

func (s *polygonRewardsStub) SuggestGasTipCap(ctx context.Context) (*big.Int, error) {
	return s.mockEthClient.SuggestGasTipCap(ctx)
}

func (s *polygonRewardsStub) EstimateGas(ctx context.Context, call ethereum.CallMsg) (uint64, error) {
	return s.mockEthClient.EstimateGas(ctx, call)
}

func (s *polygonRewardsStub) SendTransaction(_ context.Context, tx *types.Transaction) error {
	if s.sendErr != nil {
		return s.sendErr
	}
	s.sent = append(s.sent, tx)

	return nil
}

func TestBridgePolygonRewards(t *testing.T) {
	// Not parallel: sets the global helper key.
	SetTestPrivPubKey(secp256k1.GenPrivKey())
	stakeManager := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	params := mockClientParams{blockNumber: 10, baseFee: big.NewInt(100), suggestedTip: big.NewInt(2), nonce: 7, gasLimit: 90_000, chainID: 1337}

	stub := &polygonRewardsStub{mockEthClient: setupMockClient(params)}
	require.NoError(t, bridgePolygonRewards(context.Background(), time.Second, stub, stakeManager))
	require.Len(t, stub.sent, 1)
	tx := stub.sent[0]
	require.Equal(t, stakeManager, *tx.To())
	require.Equal(t, common.FromHex("0x055b93c9"), tx.Data(), "bridgePolygonRewards()")
	require.Equal(t, uint64(7), tx.Nonce())
	require.Equal(t, uint64(90_000), tx.Gas())
	require.Zero(t, tx.Value().Sign())

	// nothing to bridge: the call reverts, which fails the gas estimate
	reverting := &polygonRewardsStub{mockEthClient: setupMockClient(params)}
	reverting.estimateGasFn = func(context.Context, ethereum.CallMsg) (uint64, error) {
		return 0, errors.New("execution reverted")
	}
	require.ErrorContains(t, bridgePolygonRewards(context.Background(), time.Second, reverting, stakeManager), "execution reverted")
	require.Empty(t, reverting.sent)

	failing := &polygonRewardsStub{mockEthClient: setupMockClient(params), sendErr: errors.New("send failed")}
	require.ErrorContains(t, bridgePolygonRewards(context.Background(), time.Second, failing, stakeManager), "send failed")

	// the caller's own client: an Ethereum node that cannot be reached
	unreachable := httptest.NewServer(http.NotFoundHandler())
	unreachable.Close()
	dialed, err := ethclient.Dial(unreachable.URL)
	require.NoError(t, err)
	prevClient := mainChainClient
	mainChainClient = dialed
	t.Cleanup(func() { mainChainClient = prevClient })
	require.Error(t, (&ContractCaller{}).BridgePolygonRewards(context.Background(), stakeManager))
}
