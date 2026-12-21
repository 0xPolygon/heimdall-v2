package helper

import (
	"time"
)

// ExponentialBackoff performs exponential backoff attempts on a given action
func ExponentialBackoff(action func() error, maxValue uint, wait time.Duration) error {
	var err error

	for i := uint(0); i < maxValue; i++ {
		if err = action(); err == nil {
			return nil
		}

		// No retry follows the last attempt, and waits are capped at 10 minutes.
		if i+1 == maxValue || wait > 10*time.Minute {
			break
		}

		time.Sleep(wait)
		wait *= 2
	}

	return err
}
