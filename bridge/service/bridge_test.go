package service

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"cosmossdk.io/log"
	common "github.com/cometbft/cometbft/libs/service"
	"github.com/cometbft/cometbft/rpc/client/mocks"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"github.com/0xPolygon/heimdall-v2/helper"
)

// fakeService satisfies common.Service via the embedded (nil) interface;
// only the lifecycle methods runServices/stopBridge call are overridden.
type fakeService struct {
	common.Service
	running  bool
	startErr error
	stopErr  error
	stopped  bool
	quit     chan struct{}
}

func (f *fakeService) Start() error    { return f.startErr }
func (f *fakeService) IsRunning() bool { return f.running }
func (f *fakeService) Stop() error     { f.stopped = true; return f.stopErr }
func (f *fakeService) Quit() <-chan struct{} {
	if f.quit == nil {
		f.quit = make(chan struct{})
	}
	return f.quit
}

type fakeStoppable struct {
	err    error
	called bool
}

func (f *fakeStoppable) Stop() error { f.called = true; return f.err }

type fakeWorkerStopper struct{ called bool }

func (f *fakeWorkerStopper) StopWorker() { f.called = true }

func TestStopBridge_StopsRunningServicesAndClients(t *testing.T) {
	running := &fakeService{running: true}
	idle := &fakeService{running: false}
	qc := &fakeWorkerStopper{}
	hc := &fakeStoppable{}
	cleaned := false

	require.NoError(t, stopBridge([]common.Service{running, idle}, hc, qc, func() { cleaned = true }))
	require.True(t, qc.called)       // worker stopped
	require.True(t, running.stopped) // running service stopped
	require.False(t, idle.stopped)   // non-running service skipped
	require.True(t, hc.called)       // comet client stopped
	require.True(t, cleaned)         // shutdown cleanup runs on success
}

func TestStopBridge_ReturnsServiceStopError(t *testing.T) {
	boom := errors.New("service stop failed")
	bad := &fakeService{running: true, stopErr: boom}
	hc := &fakeStoppable{}
	cleaned := false

	require.ErrorIs(t, stopBridge([]common.Service{bad}, hc, &fakeWorkerStopper{}, func() { cleaned = true }), boom)
	require.False(t, hc.called) // returns before stopping the comet client
	require.True(t, cleaned)    // Bor/DB cleanup still runs on the error path
}

func TestStopBridge_ReturnsHTTPClientStopError(t *testing.T) {
	boom := errors.New("http client stop failed")
	hc := &fakeStoppable{err: boom}
	cleaned := false

	require.ErrorIs(t, stopBridge(nil, hc, &fakeWorkerStopper{}, func() { cleaned = true }), boom)
	require.True(t, cleaned) // Bor/DB cleanup still runs on the error path
}

func TestRunServices_PropagatesShutdownError(t *testing.T) {
	boom := errors.New("service stop failed")
	svc := &fakeService{running: true, stopErr: boom, quit: make(chan struct{})}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }() // trigger the shutdown controller

	err := runServices(ctx, []common.Service{svc}, &fakeStoppable{}, &fakeWorkerStopper{})
	require.ErrorIs(t, err, boom) // the shutdown error propagates out of runServices
	require.True(t, svc.stopped)
}

func TestRunServices_PropagatesServiceStartError(t *testing.T) {
	boom := errors.New("service start failed")
	svc := &fakeService{startErr: boom, quit: make(chan struct{})}

	err := runServices(context.Background(), []common.Service{svc}, &fakeStoppable{}, &fakeWorkerStopper{})
	require.ErrorIs(t, err, boom) // a service Start failure cancels the group and surfaces
}

func TestStartWithCtx_ReturnsQueueConnectError(t *testing.T) {
	prev := helper.Logger
	t.Cleanup(func() { helper.Logger = prev })
	var logs bytes.Buffer
	helper.Logger = log.NewLogger(&logs)

	// the test config has no amqp url, so the queue connector cannot be built
	require.Empty(t, helper.GetConfig().AmqpURL)
	err := StartWithCtx(context.Background(), client.Context{})
	require.ErrorContains(t, err, "unsupported amqp url")
	require.Contains(t, logs.String(), "Bridge: error connecting to queue")
}

func statusReply(catchingUp bool) *coretypes.ResultStatus {
	return &coretypes.ResultStatus{SyncInfo: coretypes.SyncInfo{CatchingUp: catchingUp}}
}

func TestWaitUntilSynced(t *testing.T) {
	statusErr := errors.New("rpc not up")
	tests := []struct {
		name     string
		notReady []error // one not-ready reply each; nil means catching up
	}{
		{name: "already synced returns without waiting"},
		{name: "catching up then synced waits one interval", notReady: []error{nil}},
		{name: "status errors keep waiting", notReady: []error{statusErr, statusErr}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				node := &mocks.Client{}
				for _, err := range tc.notReady {
					node.On("Status", mock.Anything).Return(statusReply(true), err).Once()
				}
				node.On("Status", mock.Anything).Return(statusReply(false), nil).Once()
				start := time.Now()

				err := waitUntilSynced(context.Background(), client.Context{}.WithClient(node), waitDuration)

				require.NoError(t, err)
				require.Equal(t, time.Duration(len(tc.notReady))*waitDuration, time.Since(start))
				node.AssertExpectations(t)
			})
		})
	}
}

func TestWaitUntilSynced_Cancelled(t *testing.T) {
	t.Run("before the first check", func(t *testing.T) {
		node := &mocks.Client{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := waitUntilSynced(ctx, client.Context{}.WithClient(node), waitDuration)

		require.ErrorIs(t, err, context.Canceled)
		node.AssertNotCalled(t, "Status", mock.Anything)
	})
	t.Run("during a wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			node := &mocks.Client{}
			node.On("Status", mock.Anything).Return(statusReply(true), nil)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			start := time.Now()

			err := waitUntilSynced(ctx, client.Context{}.WithClient(node), waitDuration)

			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Equal(t, time.Second, time.Since(start))
		})
	})
}
