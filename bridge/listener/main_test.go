package listener

import (
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	selfHealBackoffWait = time.Millisecond
	os.Exit(m.Run())
}
