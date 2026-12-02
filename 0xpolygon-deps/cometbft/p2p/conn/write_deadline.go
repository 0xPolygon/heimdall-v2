package conn

import (
	"fmt"
	"net"
	"time"
)

const defaultWriteTimeout = 45 * time.Second

type deadlineWriter struct {
	conn    net.Conn
	timeout time.Duration
}

func newDeadlineWriter(c net.Conn, timeout time.Duration) *deadlineWriter {
	if timeout <= 0 {
		timeout = defaultWriteTimeout
	}
	return &deadlineWriter{conn: c, timeout: timeout}
}

func (w *deadlineWriter) Write(p []byte) (int, error) {
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.timeout)); err != nil {
		return 0, fmt.Errorf("setting write deadline: %w", err)
	}
	return w.conn.Write(p)
}
