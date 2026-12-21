package helper

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExponentialBackoff(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		t.Parallel()

		i := 0
		outcomes := []bool{false, false, true}
		t0 := time.Now()
		err := ExponentialBackoff(func() error {
			outcome := outcomes[i]
			i++
			if outcome {
				return nil
			}
			return errors.New("bad")
		}, 3, 150*time.Millisecond)

		elapsed := time.Since(t0)

		require.NoError(t, err)
		require.Equal(t, i, 3)
		require.True(t, elapsed >= 450*time.Millisecond)
	})

	t.Run("failed", func(t *testing.T) {
		t.Parallel()

		i := 0
		t0 := time.Now()
		err := ExponentialBackoff(func() error {
			i++
			return errors.New("bad")
		}, 3, 100*time.Millisecond)

		elapsed := time.Since(t0)

		require.Error(t, err)
		require.Equal(t, i, 3)
		// 100+200ms between attempts, no wait after the last one.
		require.GreaterOrEqual(t, elapsed, 300*time.Millisecond)
		require.Less(t, elapsed, 600*time.Millisecond)
	})

	t.Run("wait above cap stops retrying", func(t *testing.T) {
		t.Parallel()

		i := 0
		t0 := time.Now()
		err := ExponentialBackoff(func() error {
			i++
			return errors.New("bad")
		}, 3, 11*time.Minute)

		require.Error(t, err)
		require.Equal(t, 1, i)
		require.Less(t, time.Since(t0), time.Second)
	})

	t.Run("success on first attempt", func(t *testing.T) {
		t.Parallel()

		i := 0
		t0 := time.Now()
		err := ExponentialBackoff(func() error {
			i++
			return nil
		}, 3, time.Second)

		require.NoError(t, err)
		require.Equal(t, 1, i)
		require.Less(t, time.Since(t0), 500*time.Millisecond)
	})
}
