package listener

import (
	"context"
	"encoding/json"
	"math/big"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/0xPolygon/heimdall-v2/bridge/util"
	"github.com/0xPolygon/heimdall-v2/helper"
)

const (
	polygonStakingListenerStr  = "polygonstaking"
	polygonStakingLastBlockKey = "polygon-staking-last-block"
	polygonStakingTask         = "sendPolygonStakingEventToHeimdall"

	// polygonStakingMaxBlocks is the most Bor blocks one poll asks logs for.
	polygonStakingMaxBlocks = 2000
	// polygonStakingLookback is how far behind the last milestone a bridge with no saved position
	// starts. Events older than that are left to the bridges that were running then.
	polygonStakingLookback = 50_000
)

// polygonStakingEvents are the events of Polygon's staking contract that Heimdall reads.
var polygonStakingEvents = map[string]bool{
	helper.ValidatorRegisteredEvent: true,
	helper.SignerUpdatedEvent:       true,
	helper.ValidatorExitedEvent:     true,
	helper.StakeUpdateEvent:         true,
}

// PolygonStakingListener reads the events of Polygon's staking contract from Bor blocks that a
// milestone has made final, and queues each for relay to Heimdall.
type PolygonStakingListener struct {
	BaseListener

	stakingAbi *abi.ABI
	pollDone   chan struct{}

	// what the listener reads from Bor and Heimdall
	filterLogs       func(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error)
	lastMilestoneEnd func(ctx context.Context) (uint64, error)
	validatorSlot    func() (bool, time.Duration, error)
}

// NewPolygonStakingListener returns a listener that decodes events with the staking contract's ABI.
func NewPolygonStakingListener(stakingAbi *abi.ABI) *PolygonStakingListener {
	pl := &PolygonStakingListener{stakingAbi: stakingAbi}
	pl.filterLogs = func(ctx context.Context, query ethereum.FilterQuery) ([]types.Log, error) {
		return pl.chainClient.FilterLogs(ctx, query)
	}
	pl.lastMilestoneEnd = func(ctx context.Context) (uint64, error) {
		return util.GetLatestMilestoneEnd(ctx, pl.cliCtx.Codec)
	}
	pl.validatorSlot = func() (bool, time.Duration, error) {
		return util.CalculateTaskDelay(pl.cliCtx.Codec)
	}

	return pl
}

// Start starts polling Bor for staking events.
func (pl *PolygonStakingListener) Start() error {
	pl.Logger.Info("PolygonStakingListener: starting")

	ctx, cancel := context.WithCancel(context.Background())
	pl.cancelSubscription = cancel
	pl.pollDone = make(chan struct{})

	go pl.pollEvents(ctx, helper.GetConfig().MilestonePollInterval)

	return nil
}

// Stop stops the listener and waits for its polling goroutine, so the bridge DB isn't closed
// under a position write still in progress.
func (pl *PolygonStakingListener) Stop() {
	pl.BaseListener.Stop()

	if pl.pollDone != nil {
		<-pl.pollDone
	}
}

func (pl *PolygonStakingListener) pollEvents(ctx context.Context, pollInterval time.Duration) {
	defer close(pl.pollDone)

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if err := pl.poll(ctx); err != nil {
				pl.Logger.Error("PolygonStakingListener: error reading staking events", "error", err)
			}
		case <-ctx.Done():
			pl.Logger.Info("PolygonStakingListener: polling stopped")
			return
		}
	}
}

// poll queues the staking events of the next blocks up to the last milestone's end, and saves
// how far it got. When anything fails the position stays, and the next poll reads the same blocks
// again: the relay task ends by itself for an event Heimdall has already applied.
func (pl *PolygonStakingListener) poll(ctx context.Context) error {
	contract := helper.GetPolygonStakingAddress()
	if contract == "" {
		return nil
	}

	end, err := pl.lastMilestoneEnd(ctx)
	if err != nil {
		return err
	}

	from := pl.nextBlock(end)
	if from > end {
		return nil
	}
	to := min(end, from+polygonStakingMaxBlocks-1)

	logs, err := pl.filterLogs(ctx, ethereum.FilterQuery{
		FromBlock: new(big.Int).SetUint64(from),
		ToBlock:   new(big.Int).SetUint64(to),
		Addresses: []common.Address{common.HexToAddress(contract)},
	})
	if err != nil {
		return err
	}
	if err := pl.queueLogs(logs); err != nil {
		return err
	}

	return pl.storageClient.Put([]byte(polygonStakingLastBlockKey), []byte(strconv.FormatUint(to, 10)), nil)
}

// nextBlock returns the block after the saved position, or where a bridge with none starts.
func (pl *PolygonStakingListener) nextBlock(milestoneEnd uint64) uint64 {
	if saved, err := pl.storageClient.Get([]byte(polygonStakingLastBlockKey), nil); err == nil {
		if last, err := strconv.ParseUint(string(saved), 10, 64); err == nil {
			return last + 1
		}
	}

	return milestoneEnd - min(milestoneEnd, polygonStakingLookback)
}

// queueLogs queues a relay task for each staking event, delayed by this validator's turn. A node
// that is not a validator relays nothing.
func (pl *PolygonStakingListener) queueLogs(logs []types.Log) error {
	if len(logs) == 0 {
		return nil
	}

	isValidator, delay, err := pl.validatorSlot()
	if err != nil || !isValidator {
		return err
	}

	for _, vLog := range logs {
		if err := pl.queueLog(vLog, delay); err != nil {
			return err
		}
	}

	return nil
}

// queueLog queues the relay task for a log, if it is one of the staking events Heimdall reads.
func (pl *PolygonStakingListener) queueLog(vLog types.Log, delay time.Duration) error {
	if vLog.Removed || len(vLog.Topics) == 0 {
		return nil
	}
	event, err := pl.stakingAbi.EventByID(vLog.Topics[0])
	if err != nil {
		return nil //nolint:nilerr // not an event of the staking contract's ABI
	}
	if !polygonStakingEvents[event.Name] {
		return nil
	}

	logBytes, err := json.Marshal(vLog)
	if err != nil {
		return err
	}
	_, err = pl.sendTask(polygonStakingTask, rootChainTaskRetryCount, delay, stringArg(event.Name), stringArg(string(logBytes)))

	return err
}
