package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"cosmossdk.io/log"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// legacyQueue is the queue machinery's own AMQP broker declared for the
	// routing key bridges before v0.14.1 published with. Nothing ever consumed
	// it, so it kept a copy of every task those bridges queued.
	legacyQueue = "machinery_task"

	// legacyDropTimeout bounds removing it: RabbitMQ deletes the backlog's
	// files before it answers.
	legacyDropTimeout = 5 * time.Minute
)

var (
	errLegacyInUse     = errors.New("queue has a consumer")
	errIfUnusedRefused = errors.New("queue type refuses if-unused")
)

// removeLegacyQueue drops the queue name in the background and logs the
// outcome. The goroutine ends when RabbitMQ answers or legacyDropTimeout
// closes its connection.
func removeLegacyQueue(url, name string, logger log.Logger) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), legacyDropTimeout)
		defer cancel()

		n, err := dropLegacyQueue(ctx, url, name, nil)
		reportLegacyDrop(logger, name, n, err)
	}()
}

// dropLegacyQueue deletes the queue name if no consumer uses it, and reports
// how many messages it held. A queue that does not exist reports 0.
//
// It deletes with if-unused, which RabbitMQ applies atomically, so a consumer
// that attaches after the check keeps the queue. Quorum queues refuse if-unused
// with a connection-level error; for them it redials and deletes on the
// consumer check alone.
//
// beforeDelete, if set, runs between the consumer check and the delete: tests
// attach a consumer in that window. It is a parameter rather than a package
// hook so parallel tests can't race on it.
func dropLegacyQueue(ctx context.Context, url, name string, beforeDelete func()) (int, error) {
	n, err := dropQueueOnce(ctx, url, name, true, beforeDelete)
	if errors.Is(err, errIfUnusedRefused) {
		return dropQueueOnce(ctx, url, name, false, beforeDelete)
	}

	return n, err
}

func dropQueueOnce(ctx context.Context, url, name string, ifUnused bool, beforeDelete func()) (int, error) {
	l, err := dial(ctx, url)
	if err != nil {
		return 0, err
	}
	defer l.close()

	stop := l.abortOn(ctx)
	defer stop()

	return deleteUnusedQueue(l.conn, name, ifUnused, beforeDelete)
}

func deleteUnusedQueue(conn *amqp.Connection, name string, ifUnused bool, beforeDelete func()) (int, error) {
	ch, err := conn.Channel()
	if err != nil {
		return 0, fmt.Errorf("open channel: %w", err)
	}

	q, err := ch.QueueDeclarePassive(name, durable, autoDelete, exclusive, noWait, nil)

	var amqpErr *amqp.Error
	switch {
	case errors.As(err, &amqpErr) && amqpErr.Code == amqp.NotFound:
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("inspect queue %s: %w", name, err)
	case q.Consumers > 0:
		return 0, errLegacyInUse
	}

	if beforeDelete != nil {
		beforeDelete()
	}

	const ifEmpty = false

	n, err := ch.QueueDelete(name, ifUnused, ifEmpty, noWait)

	switch {
	case err == nil:
		return n, nil
	case errors.As(err, &amqpErr) && amqpErr.Code == amqp.PreconditionFailed:
		return 0, errLegacyInUse
	case errors.As(err, &amqpErr) && amqpErr.Code == amqp.NotImplemented && ifUnused:
		return 0, errIfUnusedRefused
	default:
		return 0, fmt.Errorf("delete queue %s: %w", name, err)
	}
}

func reportLegacyDrop(logger log.Logger, name string, n int, err error) {
	switch {
	case errors.Is(err, errLegacyInUse):
		logger.Info("Bridge queue: kept the legacy task queue, it has a consumer", "queue", name)
	case err != nil:
		logger.Warn("Bridge queue: could not remove the legacy task queue", "queue", name, "err", err)
	case n > 0:
		logger.Info("Bridge queue: removed the legacy task queue", "queue", name, "messages", n)
	}
}
