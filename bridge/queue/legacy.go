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
	// legacyQueue is a queue machinery's own AMQP broker declared after the
	// routing key it published with, and bound to the exchange beside the task
	// queue. Nothing ever consumed it, so it kept a copy of every task queued
	// before this bridge owned its broker.
	legacyQueue = "machinery_task"

	// legacyDropTimeout bounds removing it: RabbitMQ deletes the backlog's
	// files before it answers.
	legacyDropTimeout = 5 * time.Minute
)

// removeLegacyQueue drops the queue name in the background and logs the
// outcome. The goroutine ends when RabbitMQ answers or legacyDropTimeout
// closes its connection.
func removeLegacyQueue(url, name string, logger log.Logger) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), legacyDropTimeout)
		defer cancel()

		n, err := dropLegacyQueue(ctx, url, name)
		reportLegacyDrop(logger, name, n, err)
	}()
}

// dropLegacyQueue deletes the queue name if no consumer uses it, and reports
// how many messages it held. A queue that does not exist reports 0.
func dropLegacyQueue(ctx context.Context, url, name string) (int, error) {
	l, err := dial(ctx, url)
	if err != nil {
		return 0, err
	}
	defer l.close()

	stop := l.abortOn(ctx)
	defer stop()

	return deleteUnusedQueue(l.conn, name)
}

func deleteUnusedQueue(conn *amqp.Connection, name string) (int, error) {
	ch, err := conn.Channel()
	if err != nil {
		return 0, fmt.Errorf("open channel: %w", err)
	}

	const ifUnused, ifEmpty = true, false

	n, err := ch.QueueDelete(name, ifUnused, ifEmpty, noWait)
	if err != nil {
		return 0, fmt.Errorf("delete queue %s: %w", name, err)
	}

	return n, nil
}

func reportLegacyDrop(logger log.Logger, name string, n int, err error) {
	var amqpErr *amqp.Error

	switch {
	case errors.As(err, &amqpErr) && amqpErr.Code == amqp.PreconditionFailed:
		logger.Info("Bridge queue: kept the legacy task queue, it has a consumer", "queue", name)
	case err != nil:
		logger.Warn("Bridge queue: could not remove the legacy task queue", "queue", name, "err", err)
	case n > 0:
		logger.Info("Bridge queue: removed the legacy task queue", "queue", name, "messages", n)
	}
}
