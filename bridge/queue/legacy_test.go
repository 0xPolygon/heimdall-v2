package queue

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"
)

type logLine struct {
	level, msg string
	keyVals    []any
}

func recordingLogger(lines *[]logLine) fakeLogger {
	at := func(level string) func(string, ...any) {
		return func(msg string, keyVals ...any) { *lines = append(*lines, logLine{level, msg, keyVals}) }
	}

	return fakeLogger{debug: at("debug"), info: at("info"), warn: at("warn"), err: at("error")}
}

func TestReportLegacyDrop(t *testing.T) {
	inUse := fmt.Errorf("drop: %w", errLegacyInUse)

	tests := []struct {
		name  string
		n     int
		err   error
		level string
		msg   string
		vals  []any
	}{
		{"removed", 7, nil, "info", "Bridge queue: removed the legacy task queue", []any{"queue", "old", "messages", 7}},
		{"kept for its consumer", 0, inUse, "info", "Bridge queue: kept the legacy task queue, it has a consumer", []any{"queue", "old"}},
		{"other amqp error", 0, &amqp.Error{Code: amqp.AccessRefused}, "warn", "Bridge queue: could not remove the legacy task queue", nil},
		{"dial error", 0, errors.New("dial"), "warn", "Bridge queue: could not remove the legacy task queue", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var lines []logLine
			reportLegacyDrop(recordingLogger(&lines), "old", tt.n, tt.err)

			require.Len(t, lines, 1)
			require.Equal(t, tt.level, lines[0].level)
			require.Equal(t, tt.msg, lines[0].msg)

			if tt.vals != nil {
				require.Equal(t, tt.vals, lines[0].keyVals)
			}
		})
	}

	t.Run("nothing to remove", func(t *testing.T) {
		var lines []logLine
		reportLegacyDrop(recordingLogger(&lines), "old", 0, nil)
		require.Empty(t, lines)
	})
}

func TestConnectorAMQPRemovesLegacyQueue(t *testing.T) {
	cnf := amqpTestConfig(t)
	legacy := cnf.DefaultQueue + ".legacy"
	t.Cleanup(func() { deleteQueues(t, cnf.Broker, cnf.DefaultQueue, legacy) })

	conn, err := amqp.Dial(cnf.Broker)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	ch, err := conn.Channel()
	require.NoError(t, err)
	_, err = ch.QueueDeclare(legacy, true, false, false, false, nil)
	require.NoError(t, err)
	require.NoError(t, ch.Publish("", legacy, false, false, amqp.Publishing{Body: []byte("{}")}))

	qc, err := newConnector(cnf, legacy)
	require.NoError(t, err)
	t.Cleanup(qc.StopWorker)

	require.Eventually(t, func() bool {
		probe, err := conn.Channel()
		if err != nil {
			return false
		}
		defer func() { _ = probe.Close() }()

		_, err = probe.QueueDeclarePassive(legacy, true, false, false, false, nil)
		return err != nil
	}, 10*time.Second, 20*time.Millisecond)
}

func TestDeleteUnusedQueueOnAClosedConnection(t *testing.T) {
	cnf := amqpTestConfig(t)

	conn, err := amqp.Dial(cnf.Broker)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	n, err := deleteUnusedQueue(conn, cnf.DefaultQueue, true)
	require.ErrorContains(t, err, "open channel")
	require.Zero(t, n)
}

func TestDropLegacyQueueFailsToDial(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	n, err := dropLegacyQueue(ctx, "amqp://guest:guest@127.0.0.1:1/", legacyQueue)
	require.Error(t, err)
	require.Zero(t, n)
}

func TestDropLegacyQueueAMQP(t *testing.T) {
	f := newAMQPFixture(t)

	// each subtest gets a queue of its own, so any of them runs alone
	declare := func(t *testing.T, queueType string, messages int) string {
		t.Helper()

		name := fmt.Sprintf("%s.legacy.%s.%d", f.broker.queue, queueType, messages)
		t.Cleanup(func() { deleteQueues(t, f.broker.url, name) })

		_, err := f.admin.QueueDeclare(name, true, false, false, false, amqp.Table{"x-queue-type": queueType})
		require.NoError(t, err)

		for range messages {
			require.NoError(t, f.admin.Publish("", name, false, false, amqp.Publishing{Body: []byte("{}")}))
		}

		require.Eventually(t, func() bool {
			q, err := f.inspect(name)
			return err == nil && q.Messages == messages
		}, 5*time.Second, 10*time.Millisecond)

		return name
	}

	for _, queueType := range []string{"classic", "quorum"} {
		t.Run("removes an unused "+queueType+" queue and its backlog", func(t *testing.T) {
			name := declare(t, queueType, 3)

			n, err := dropLegacyQueue(t.Context(), f.broker.url, name)
			require.NoError(t, err)
			require.Equal(t, 3, n)

			_, err = f.inspect(name)
			require.Error(t, err, "the queue is gone")
		})

		t.Run("keeps a "+queueType+" queue with a consumer", func(t *testing.T) {
			name := declare(t, queueType, 2)

			ch, err := f.conn.Channel()
			require.NoError(t, err)
			_, err = ch.Consume(name, "legacy-reader", false, false, false, false, nil)
			require.NoError(t, err)

			_, err = dropLegacyQueue(t.Context(), f.broker.url, name)
			require.ErrorIs(t, err, errLegacyInUse)

			// the unacked deliveries go back to the queue once the consumer leaves
			require.NoError(t, ch.Close())
			require.Eventually(t, func() bool {
				q, err := f.inspect(name)
				return err == nil && q.Messages == 2
			}, 5*time.Second, 10*time.Millisecond, "the queue is kept with its messages")
		})
	}

	t.Run("keeps a classic queue whose consumer attaches after the check", func(t *testing.T) {
		name := declare(t, "classic", 4)

		var late *amqp.Channel
		beforeLegacyDelete = func() {
			ch, err := f.conn.Channel()
			require.NoError(t, err)
			_, err = ch.Consume(name, "late-reader", false, false, false, false, nil)
			require.NoError(t, err)
			late = ch
		}
		t.Cleanup(func() { beforeLegacyDelete = func() {} })

		_, err := dropLegacyQueue(t.Context(), f.broker.url, name)
		require.ErrorIs(t, err, errLegacyInUse)

		require.NotNil(t, late)
		require.NoError(t, late.Close())
		require.Eventually(t, func() bool {
			q, err := f.inspect(name)
			return err == nil && q.Messages == 4
		}, 5*time.Second, 10*time.Millisecond, "the queue is kept with its messages")
	})

	t.Run("reports a failed delete", func(t *testing.T) {
		name := declare(t, "classic", 1)

		conn, err := amqp.Dial(f.broker.url)
		require.NoError(t, err)

		beforeLegacyDelete = func() { _ = conn.Close() }
		t.Cleanup(func() { beforeLegacyDelete = func() {} })

		n, err := deleteUnusedQueue(conn, name, true)
		require.ErrorContains(t, err, "delete queue")
		require.Zero(t, n)
	})

	t.Run("does nothing when the queue is absent", func(t *testing.T) {
		n, err := dropLegacyQueue(t.Context(), f.broker.url, f.broker.queue+".absent")
		require.NoError(t, err)
		require.Zero(t, n)
	})

	t.Run("reports a queue it cannot inspect", func(t *testing.T) {
		// another connection's exclusive queue answers a passive declare with RESOURCE_LOCKED
		name := f.broker.queue + ".exclusive"
		_, err := f.admin.QueueDeclare(name, false, true, true, false, nil)
		require.NoError(t, err)

		_, err = dropLegacyQueue(t.Context(), f.broker.url, name)
		require.ErrorContains(t, err, "inspect queue")
	})

	t.Run("stops with its context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := dropLegacyQueue(ctx, f.broker.url, f.broker.queue+".absent")
		require.Error(t, err)
	})
}
