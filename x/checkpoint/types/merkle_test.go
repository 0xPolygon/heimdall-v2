package types_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
	helpermocks "github.com/0xPolygon/heimdall-v2/helper/mocks"
	borTypes "github.com/0xPolygon/heimdall-v2/x/bor/types"
	checkpointTypes "github.com/0xPolygon/heimdall-v2/x/checkpoint/types"
)

func TestIsValidCheckpoint_BorQueryFailures_WrapDistinctSentinels(t *testing.T) {
	tests := []struct {
		name      string
		setupMock func(*helpermocks.IContractCaller)
		// Unique (end, confirmations) per row avoids the package-level existsCache.
		start, end, checkpointLength, confirmations uint64
		wantSentinel                                error
	}{
		{
			name: "ethereum.NotFound or nil header -> (false, nil)",
			setupMock: func(c *helpermocks.IContractCaller) {
				c.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(false, nil)
			},
			start: 100_000, end: 200_000, checkpointLength: 256, confirmations: 10,
			wantSentinel: borTypes.ErrBorBlockNotFound,
		},
		{
			name: "JSON-RPC failure -> (false, err)",
			setupMock: func(c *helpermocks.IContractCaller) {
				c.On("CheckIfBlocksExist", mock.Anything, mock.Anything).
					Return(false, fmt.Errorf("bor unreachable"))
			},
			start: 300_000, end: 400_000, checkpointLength: 256, confirmations: 10,
			wantSentinel: borTypes.ErrFailedToQueryBor,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller := new(helpermocks.IContractCaller)
			tt.setupMock(caller)

			ok, err := checkpointTypes.IsValidCheckpoint(
				context.Background(),
				tt.start,
				tt.end,
				[]byte{0xde, 0xad},
				tt.checkpointLength,
				caller,
				tt.confirmations,
			)

			require.False(t, ok)
			require.Error(t, err)
			require.True(t,
				errors.Is(err, tt.wantSentinel),
				"expected errors.Is(err, %v); got %v", tt.wantSentinel, err,
			)
			require.True(t,
				strings.Contains(err.Error(), fmt.Sprintf("target=%d", tt.end+tt.confirmations)),
				"expected target=%d in error; got %v", tt.end+tt.confirmations, err,
			)
		})
	}
}

// TestIsValidCheckpoint_ContractCallerPanic verifies a panic inside the
// external contract caller is recovered as a plain error, not a crash, and
// that the recovered error matches the tolerateBorErr sentinel
// (ErrFailedToQueryBor). See wrapBorQueryError's doc comment for why.
func TestIsValidCheckpoint_ContractCallerPanic(t *testing.T) {
	tests := []struct {
		name      string
		setupMock func(*helpermocks.IContractCaller)
		// Unique (end, confirmations) per row avoids the package-level existsCache.
		start, end, checkpointLength, confirmations uint64
	}{
		{
			name: "panic in CheckIfBlocksExist is recovered as an error",
			setupMock: func(c *helpermocks.IContractCaller) {
				c.On("CheckIfBlocksExist", mock.Anything, mock.Anything).
					Run(func(mock.Arguments) { panic("bor client exploded") })
			},
			start: 500_000, end: 600_000, checkpointLength: 256, confirmations: 10,
		},
		{
			name: "panic in GetRootHash is recovered as an error",
			setupMock: func(c *helpermocks.IContractCaller) {
				c.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(true, nil)
				c.On("GetRootHash", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
					Run(func(mock.Arguments) { panic("bor client exploded") })
			},
			start: 700_000, end: 800_000, checkpointLength: 256, confirmations: 10,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caller := new(helpermocks.IContractCaller)
			tt.setupMock(caller)

			ok, err := checkpointTypes.IsValidCheckpoint(
				context.Background(),
				tt.start,
				tt.end,
				[]byte{0xde, 0xad},
				tt.checkpointLength,
				caller,
				tt.confirmations,
			)

			require.False(t, ok)
			require.Error(t, err)
			require.Contains(t, err.Error(), "bor client exploded")
			require.True(t, errors.Is(err, helper.ErrRecoveredPanic),
				"expected errors.Is(err, helper.ErrRecoveredPanic); got %v", err)
			require.True(t, errors.Is(err, borTypes.ErrFailedToQueryBor),
				"a recovered panic must match the tolerateBorErr sentinel here; got %v", err)
		})
	}
}

// TestIsValidCheckpoint_ChecksExactBlockExistenceTarget locks down that
// CheckIfBlocksExist is queried at end+confirmations (not end-confirmations
// or any other combination): the target block for existence checking must
// be past the requested confirmations, not before it.
func TestIsValidCheckpoint_ChecksExactBlockExistenceTarget(t *testing.T) {
	checkpointTypes.ResetValidationCaches()
	caller := new(helpermocks.IContractCaller)
	const end, confirmations = uint64(900_000), uint64(12)
	caller.On("CheckIfBlocksExist", mock.Anything, end+confirmations).Return(true, nil)
	caller.On("GetRootHash", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]byte{0xde, 0xad}, nil)

	ok, err := checkpointTypes.IsValidCheckpoint(
		context.Background(),
		100,
		end,
		[]byte{0xde, 0xad},
		256,
		caller,
		confirmations,
	)

	require.NoError(t, err)
	require.True(t, ok)
	caller.AssertCalled(t, "CheckIfBlocksExist", mock.Anything, end+confirmations)
}

func TestResetValidationCachesQueriesBorAgain(t *testing.T) {
	checkpointTypes.ResetValidationCaches()
	const start, end, length, confirmations = 900_000, 900_100, 256, 7
	root := []byte{0xbe, 0xef}

	valid := new(helpermocks.IContractCaller)
	valid.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(true, nil)
	valid.On("GetRootHash", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(root, nil)
	ok, err := checkpointTypes.IsValidCheckpoint(context.Background(), start, end, root, length, valid, confirmations)
	require.NoError(t, err)
	require.True(t, ok)

	checkpointTypes.ResetValidationCaches()

	down := new(helpermocks.IContractCaller)
	down.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(false, errors.New("bor unreachable"))
	_, err = checkpointTypes.IsValidCheckpoint(context.Background(), start, end, root, length, down, confirmations)
	require.ErrorIs(t, err, borTypes.ErrFailedToQueryBor, "after a reset the cached existence answer is gone")
	down.AssertExpectations(t)

	reorged := new(helpermocks.IContractCaller)
	reorged.On("CheckIfBlocksExist", mock.Anything, mock.Anything).Return(true, nil)
	reorged.On("GetRootHash", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return([]byte{0xca, 0xfe}, nil)
	ok, err = checkpointTypes.IsValidCheckpoint(context.Background(), start, end, root, length, reorged, confirmations)
	require.NoError(t, err)
	require.False(t, ok, "after a reset the cached root is gone")
	reorged.AssertExpectations(t)
}

func TestIsValidCheckpointRootUsesRequestedDepth(t *testing.T) {
	const length = uint64(256)
	// Use a new range on every run because the package cache outlives the test.
	start := uint64(time.Now().UnixNano())
	end := start + 99
	caller := new(helpermocks.IContractCaller)
	for _, depth := range []uint64{3, 6} {
		root := []byte{byte(depth)}
		caller.On("CheckIfBlocksExist", mock.Anything, end+depth).Return(true, nil).Once()
		caller.On("GetRootHash", mock.Anything, start, end, length).Return(root, nil).Once()
		ok, err := checkpointTypes.IsValidCheckpoint(context.Background(), start, end, root, length, caller, depth)
		require.NoError(t, err)
		require.True(t, ok)
	}
	caller.AssertExpectations(t)
}

func TestCarriedCheckpointDoesNotExtendSharedCache(t *testing.T) {
	caller := new(helpermocks.IContractCaller)
	start := uint64(time.Now().UnixNano())
	const length, depth = uint64(256), uint64(6)
	end := start + 10
	for i, ctx := range []context.Context{helper.WithVoteReceipts(context.Background()), context.Background()} {
		root := []byte{byte(i + 1)}
		caller.On("CheckIfBlocksExist", mock.Anything, end+depth).Return(true, nil).Once()
		caller.On("GetRootHash", mock.Anything, start, end, length).Return(root, nil).Once()
		ok, err := checkpointTypes.IsValidCheckpoint(ctx, start, end, root, length, caller, depth)
		require.NoError(t, err)
		require.True(t, ok)
	}
	caller.AssertExpectations(t)
}
