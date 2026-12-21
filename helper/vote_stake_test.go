package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	ethTypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/contracts/stakemanager"
)

// A missing header is an unavailable observation, including on the second read of a retry.
func scriptedStakeHeaders(t *testing.T, heights ...int64) *ethclient.Client {
	t.Helper()
	var n atomic.Int32
	stub := &rpcStub{result: func(string) string {
		i := int(n.Add(1)) - 1
		if i >= len(heights) || heights[i] < 0 {
			return "null"
		}
		header := &ethTypes.Header{Number: big.NewInt(heights[i]), Difficulty: big.NewInt(1)}
		data, err := json.Marshal(header)
		if err != nil {
			panic(err)
		}
		return string(data)
	}}
	return ethclient.NewClient(stub.client(t))
}

func TestStakeReadFailsClosedOnMissingOrMovingHead(t *testing.T) {
	ctx := WithVoteReceipts(context.Background())
	for _, tc := range []struct {
		name  string
		heads []int64
	}{{"vote head missing", []int64{-1}}, {"live head missing", []int64{2, -1}}, {"another change", []int64{2, 3}}} {
		t.Run(tc.name, func(t *testing.T) {
			c := &ContractCaller{voteCarry: newVoteCarry(), MainChainClient: scriptedStakeHeaders(t, tc.heads...), MainChainTimeout: time.Second}
			t.Cleanup(c.CloseVoteReads)
			old := stakeObservation{head: stakeHead{id: hashN(1), pin: hashN(1)}}
			old.validator.ValId = 7
			carried := startCarried(c, validatorKeyOf(nil, 7), true, time.Second, stakeObserved, func(context.Context) (stakeObservation, error) { return old, nil })
			<-carried.done
			v, err := c.GetValidatorInfo(ctx, 7, nil)
			require.Error(t, err)
			require.Zero(t, v.ValId)
		})
	}
}

func TestStakeLegacyProviderRejectsUnverifiableReads(t *testing.T) {
	expected := (&ethTypes.Header{Number: big.NewInt(20), Difficulty: big.NewInt(1)}).Hash()
	for _, tc := range []struct {
		name    string
		heads   []int64
		badCall bool
	}{
		{"opening head missing", []int64{-1}, false}, {"opening head changed", []int64{21}, false},
		{"closing head missing", []int64{20, -1}, false}, {"call failed", []int64{20}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			contract := &rpcStub{reject: func(p []json.RawMessage) bool { return tc.badCall || p[1][0] == '{' }, result: func(string) string {
				return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, 0, 0, 0x1234, 0, 1)
			}}
			inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x2"), ethclient.NewClient(contract.client(t)))
			require.NoError(t, err)
			c := &ContractCaller{MainChainTimeout: time.Second, MainChainClient: scriptedStakeHeaders(t, tc.heads...)}
			v, err := c.readStakeAtHead(context.Background(), 7, inst, stakeHead{id: expected, pin: expected})
			require.Error(t, err)
			require.Zero(t, v.ValId)
		})
	}
}

// An L1 header with fields Heimdall cannot decode hashes differently locally. Calls and
// receipt checks must use the hash the endpoint reports.
func TestStakeReadPinsReportedL1Hash(t *testing.T) {
	reported := hashN(42)
	header, err := json.Marshal(&ethTypes.Header{Number: big.NewInt(20), Difficulty: big.NewInt(1)})
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(header, &fields))
	fields["hash"], fields["slotNumber"] = reported, "0x14"
	header, err = json.Marshal(fields)
	require.NoError(t, err)
	var pinned atomic.Value
	stub := &rpcStub{
		onRequest: func(method string, params []json.RawMessage) {
			if method == "eth_call" {
				pinned.Store(string(params[1]))
			}
		},
		result: func(method string) string {
			if method == "eth_getBlockByNumber" {
				return string(header)
			}
			return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, 9, 0, 0x1234, 0, 1)
		},
	}
	client := ethclient.NewClient(stub.client(t))
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x02"), client)
	require.NoError(t, err)
	c := &ContractCaller{voteCarry: newVoteCarry(), MainChainClient: client, MainChainTimeout: time.Second}
	t.Cleanup(c.CloseVoteReads)

	v, err := c.GetValidatorInfo(WithVoteReceipts(context.Background()), 7, inst)
	require.NoError(t, err)
	require.EqualValues(t, 7, v.ValId)
	require.Contains(t, pinned.Load(), reported.Hex())

	hash, err := c.l1CanonicalHash(context.Background(), big.NewInt(20))
	require.NoError(t, err)
	require.Equal(t, reported, hash)
}

func TestVoteReadDirectCallersKeepLiveReads(t *testing.T) {
	ctx := context.Background()
	c := &ContractCaller{BorChainTimeout: time.Second, BorChainClient: scriptedStakeHeaders(t, 20, 21), MainChainTimeout: time.Second}
	for _, n := range []int64{20, 21} {
		h, err := c.GetBorChainBlock(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, n, h.Number.Int64())
	}
	contract := &rpcStub{result: func(string) string {
		return fmt.Sprintf(`"0x%064x%064x%064x%064x%064x%064x%064x%064x"`, big.NewInt(1e18), 0, 1, 9, 0, 0x1234, 0, 1)
	}}
	inst, err := stakemanager.NewStakemanager(common.HexToAddress("0x02"), ethclient.NewClient(contract.client(t)))
	require.NoError(t, err)
	for _, callCtx := range []context.Context{ctx, WithVoteReceipts(ctx)} {
		v, err := c.GetValidatorInfo(callCtx, 7, inst)
		require.NoError(t, err)
		require.EqualValues(t, 7, v.ValId)
		require.EqualValues(t, 9, v.EndEpoch)
	}
	require.EqualValues(t, 2, contract.calls.Load())
}
