package listener

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cosmossdk.io/log"
	"github.com/RichardKnop/machinery/v1/tasks"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	serverconfig "github.com/cosmos/cosmos-sdk/server/config"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/storage"

	"github.com/0xPolygon/heimdall-v2/contracts/polygonstaking"
	"github.com/0xPolygon/heimdall-v2/helper"
)

const testPolygonStaking = "0x00000000000000000000000000000000000000cc"

// useStakingContract sets the global staking contract address, so its tests cannot run in parallel.
func useStakingContract(t *testing.T, address string) {
	t.Helper()

	previous := helper.GetPolygonStakingAddress()
	helper.SetPolygonStakingAddress(address)
	t.Cleanup(func() { helper.SetPolygonStakingAddress(previous) })
}

// polygonStakingEnv is a PolygonStakingListener with Bor, Heimdall and the task queue stubbed.
type polygonStakingEnv struct {
	*PolygonStakingListener
	queue *mockQueueConnector

	milestoneEnd uint64
	milestoneErr error
	logs         []types.Log
	logsErr      error
	isValidator  bool
	slotErr      error
	queries      []ethereum.FilterQuery
}

func newPolygonStakingEnv(t *testing.T) *polygonStakingEnv {
	t.Helper()

	stakingABI, err := polygonstaking.PolygonstakingMetaData.GetAbi()
	require.NoError(t, err)
	db, err := leveldb.Open(storage.NewMemStorage(), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	env := &polygonStakingEnv{PolygonStakingListener: NewPolygonStakingListener(stakingABI), queue: new(mockQueueConnector), isValidator: true}
	env.BaseListener = newTestBaseListener(env.queue)
	env.storageClient = db
	env.lastMilestoneEnd = func(context.Context) (uint64, error) { return env.milestoneEnd, env.milestoneErr }
	env.validatorSlot = func() (bool, time.Duration, error) { return env.isValidator, 3 * time.Second, env.slotErr }
	env.filterLogs = func(_ context.Context, query ethereum.FilterQuery) ([]types.Log, error) {
		env.queries = append(env.queries, query)
		return env.logs, env.logsErr
	}

	return env
}

func (e *polygonStakingEnv) position(t *testing.T) (uint64, bool) {
	t.Helper()

	saved, err := e.storageClient.Get([]byte(polygonStakingLastBlockKey), nil)
	if errors.Is(err, leveldb.ErrNotFound) {
		return 0, false
	}
	require.NoError(t, err)
	last, err := strconv.ParseUint(string(saved), 10, 64)
	require.NoError(t, err)

	return last, true
}

func (e *polygonStakingEnv) event(name string, block uint64) types.Log {
	return types.Log{Topics: []common.Hash{e.stakingAbi.Events[name].ID}, BlockNumber: block, TxHash: common.HexToHash("0xaa")}
}

func TestPolygonStakingListenerPoll(t *testing.T) {
	useStakingContract(t, testPolygonStaking)
	contract := common.HexToAddress(testPolygonStaking)
	ctx := context.Background()

	env := newPolygonStakingEnv(t)
	registered, updated := env.event(helper.ValidatorRegisteredEvent, 4), env.event(helper.StakeUpdateEvent, 9)
	signerUpdated, exited := env.event(helper.SignerUpdatedEvent, 9), env.event(helper.ValidatorExitedEvent, 10)
	removed := env.event(helper.StakeUpdateEvent, 9)
	removed.Removed = true
	unknown := types.Log{Topics: []common.Hash{common.HexToHash("0x01")}}
	env.logs = []types.Log{registered, removed, unknown, {}, updated, signerUpdated, exited}

	var queued []*tasks.Signature
	env.queue.On("SendTask", mock.Anything).Run(func(args mock.Arguments) {
		queued = append(queued, args.Get(0).(*tasks.Signature))
	}).Return(nil, nil)

	// a bridge with no saved position and a short chain starts at the first block
	env.milestoneEnd = 10
	before := time.Now()
	require.NoError(t, env.poll(ctx))
	require.Len(t, env.queries, 1)
	require.Equal(t, ethereum.FilterQuery{FromBlock: big.NewInt(0), ToBlock: big.NewInt(10), Addresses: []common.Address{contract}}, env.queries[0])
	require.Len(t, queued, 4)
	for i, want := range []struct {
		name string
		log  types.Log
	}{
		{helper.ValidatorRegisteredEvent, registered}, {helper.StakeUpdateEvent, updated},
		{helper.SignerUpdatedEvent, signerUpdated}, {helper.ValidatorExitedEvent, exited},
	} {
		logBytes, err := json.Marshal(want.log)
		require.NoError(t, err)
		require.Equal(t, polygonStakingTask, queued[i].Name)
		require.Equal(t, rootChainTaskRetryCount, queued[i].RetryCount)
		require.Equal(t, []tasks.Arg{stringArg(want.name), stringArg(string(logBytes))}, queued[i].Args)
		require.False(t, queued[i].ETA.Before(before.Add(3*time.Second)), "delayed by the validator's turn")
	}
	last, ok := env.position(t)
	require.True(t, ok)
	require.Equal(t, uint64(10), last)

	// nothing new is final
	require.NoError(t, env.poll(ctx))
	require.Len(t, env.queries, 1)

	// the next blocks, at most polygonStakingMaxBlocks of them. With no events in them the
	// validator's turn is not looked up.
	env.logs, env.milestoneEnd, env.slotErr = nil, 11, errors.New("not asked")
	require.NoError(t, env.poll(ctx))
	require.Equal(t, big.NewInt(11), env.queries[1].FromBlock)
	require.Equal(t, big.NewInt(11), env.queries[1].ToBlock)

	env.milestoneEnd = 11 + polygonStakingMaxBlocks + 5
	require.NoError(t, env.poll(ctx))
	require.Equal(t, big.NewInt(12), env.queries[2].FromBlock)
	require.Equal(t, big.NewInt(11+polygonStakingMaxBlocks), env.queries[2].ToBlock)
	last, _ = env.position(t)
	require.Equal(t, uint64(11+polygonStakingMaxBlocks), last)
	require.Len(t, queued, 4)
}

func TestPolygonStakingListenerStartsBehindTheLastMilestone(t *testing.T) {
	t.Parallel()

	for milestoneEnd, want := range map[uint64]uint64{
		0:                          0,
		polygonStakingLookback:     0,
		polygonStakingLookback + 1: 1,
		polygonStakingLookback * 3: polygonStakingLookback * 2,
	} {
		env := newPolygonStakingEnv(t)
		require.Equal(t, want, env.nextBlock(milestoneEnd), "milestone end %d", milestoneEnd)

		// a saved position wins, and one that cannot be read is ignored
		require.NoError(t, env.storageClient.Put([]byte(polygonStakingLastBlockKey), []byte("41"), nil))
		require.Equal(t, uint64(42), env.nextBlock(milestoneEnd))
		require.NoError(t, env.storageClient.Put([]byte(polygonStakingLastBlockKey), []byte("x"), nil))
		require.Equal(t, want, env.nextBlock(milestoneEnd))
	}
}

// The position moves only past blocks whose events were all queued.
func TestPolygonStakingListenerKeepsItsPositionOnFailure(t *testing.T) {
	useStakingContract(t, testPolygonStaking)
	ctx := context.Background()
	failure := errors.New("failed")

	for name, breakIt := range map[string]func(*polygonStakingEnv){
		"no milestone":      func(env *polygonStakingEnv) { env.milestoneErr = failure },
		"bor logs":          func(env *polygonStakingEnv) { env.logsErr = failure },
		"validator slot":    func(env *polygonStakingEnv) { env.slotErr = failure },
		"task not queued":   func(env *polygonStakingEnv) { env.queue.On("SendTask", mock.Anything).Return(nil, failure) },
		"position not kept": func(env *polygonStakingEnv) { require.NoError(t, env.storageClient.Close()) },
	} {
		t.Run(name, func(t *testing.T) {
			env := newPolygonStakingEnv(t)
			env.milestoneEnd, env.logs = 10, []types.Log{env.event(helper.ValidatorExitedEvent, 4)}
			if name != "task not queued" {
				env.queue.On("SendTask", mock.Anything).Return(nil, nil).Maybe()
			}
			breakIt(env)

			require.Error(t, env.poll(ctx))
			if name != "position not kept" {
				_, ok := env.position(t)
				require.False(t, ok)
			}
		})
	}

	t.Run("a node that is not a validator relays nothing", func(t *testing.T) {
		env := newPolygonStakingEnv(t)
		env.milestoneEnd, env.logs, env.isValidator = 10, []types.Log{env.event(helper.ValidatorExitedEvent, 4)}, false

		require.NoError(t, env.poll(ctx))
		env.queue.AssertNotCalled(t, "SendTask", mock.Anything)
		last, ok := env.position(t)
		require.True(t, ok)
		require.Equal(t, uint64(10), last)
	})

	t.Run("no staking contract", func(t *testing.T) {
		useStakingContract(t, "")

		env := newPolygonStakingEnv(t)
		env.milestoneErr = failure
		require.NoError(t, env.poll(ctx))
	})
}

// syncBuffer is a log sink that the polling goroutine and the test share.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestPolygonStakingListenerPollsUntilStopped(t *testing.T) {
	useStakingContract(t, testPolygonStaking)
	const pollFailed = "error reading staking events"

	start := func(milestoneErr error) (*polygonStakingEnv, *syncBuffer) {
		env, logs := newPolygonStakingEnv(t), new(syncBuffer)
		env.milestoneEnd, env.milestoneErr = 10, milestoneErr
		env.Logger = log.NewLogger(logs, log.ColorOption(false))
		env.Stop() // not started

		ctx, cancel := context.WithCancel(context.Background())
		env.cancelSubscription = cancel
		env.pollDone = make(chan struct{})
		go env.pollEvents(ctx, time.Millisecond)

		return env, logs
	}
	stop := func(env *polygonStakingEnv) {
		env.Stop()
		select {
		case <-env.pollDone:
		default:
			t.Fatal("Stop returned before the polling goroutine ended")
		}
	}

	env, logs := start(nil)
	require.Eventually(t, func() bool {
		_, ok := env.position(t)
		return ok
	}, 5*time.Second, 5*time.Millisecond)
	stop(env)
	require.NotContains(t, logs.String(), pollFailed)
	require.Contains(t, logs.String(), "polling stopped")

	env, logs = start(errors.New("no milestone yet"))
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), pollFailed) }, 5*time.Second, 5*time.Millisecond)
	stop(env)
}

// A listener built for the bridge reads the last milestone from Heimdall's API.
func TestPolygonStakingListenerReadsHeimdall(t *testing.T) {
	// Not parallel: points the global helper config and client at a stub.
	heimdall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/milestones/latest", r.URL.Path)
		_, _ = w.Write([]byte(`{"milestone":{"end_block":"77"}}`))
	}))
	t.Cleanup(heimdall.Close)

	previous := helper.Client
	helper.Client = heimdall.Client()
	t.Cleanup(func() { helper.Client = previous })
	cfg := helper.CustomAppConfig{Config: *serverconfig.DefaultConfig(), Custom: helper.GetDefaultHeimdallConfig()}
	cfg.Config.API.Address = heimdall.URL
	helper.SetTestConfig(cfg)

	listener := NewPolygonStakingListener(nil)
	listener.cliCtx = client.Context{}.WithCodec(codec.NewProtoCodec(codectypes.NewInterfaceRegistry()))

	end, err := listener.lastMilestoneEnd(context.Background())
	require.NoError(t, err)
	require.Equal(t, uint64(77), end)

	// Bor and the rest of Heimdall's API cannot be reached
	heimdall.Close()
	bor, err := ethclient.Dial(heimdall.URL)
	require.NoError(t, err)
	listener.chainClient = bor
	_, err = listener.filterLogs(context.Background(), ethereum.FilterQuery{})
	require.Error(t, err)
	_, _, err = listener.validatorSlot()
	require.Error(t, err)
}
