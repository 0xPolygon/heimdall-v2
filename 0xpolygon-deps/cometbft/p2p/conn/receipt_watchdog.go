package conn

import (
	"errors"
	"sync/atomic"
	"time"
)

const defaultTrackedSendTimeout = 2 * time.Minute

var errTrackedSendTimeout = errors.New("tracked send was not flushed within the tracked send timeout")

func trackedSendTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return defaultTrackedSendTimeout
	}
	return timeout
}

func (c *MConnection) watchReceipts(quit <-chan struct{}) {
	timeout := trackedSendTimeout(c.config.TrackedSendTimeout)
	ticker := time.NewTicker(receiptCheckInterval(timeout))
	defer ticker.Stop()
	for {
		select {
		case <-quit:
			return
		case now := <-ticker.C:
			if c.receiptExpired(now, timeout) {
				c.Logger.Error("Stopping connection with an unflushed tracked send", "conn", c, "timeout", timeout)
				c.stopForTrackedSendTimeout()
				return
			}
		}
	}
}

func receiptCheckInterval(timeout time.Duration) time.Duration {
	return timeout / 4
}

func trackedSendAllowance(timeout time.Duration, bytes, sendRate int64) time.Duration {
	if sendRate <= 0 {
		return timeout
	}
	return timeout + time.Duration(2*float64(bytes)/float64(sendRate)*float64(time.Second))
}

func (c *MConnection) receiptExpired(now time.Time, timeout time.Duration) bool {
	progress := c.sendMonitor.Status().Bytes
	c.receiptMu.Lock()
	defer c.receiptMu.Unlock()
	for receipt := range c.receipts {
		if now.Sub(receipt.queued) > trackedSendAllowance(timeout, progress-receipt.progress, c.config.SendRate) {
			return true
		}
	}
	return false
}

func (c *MConnection) stopForTrackedSendTimeout() {
	reported := atomic.CompareAndSwapUint32(&c.errored, 0, 1)
	_ = c.Stop()
	if reported && c.onError != nil {
		c.onError(errTrackedSendTimeout)
	}
}
