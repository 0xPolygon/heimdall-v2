package helper

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

// cancelOnClose cancels the per-attempt context when the response body is
// closed, mirroring how http.Client ties a request's timeout to its body.
type cancelOnClose struct {
	body   io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Read(p []byte) (int, error) { return c.body.Read(p) }

func (c *cancelOnClose) Close() error {
	c.cancel()
	return c.body.Close()
}

// bufferBody reads the whole response body and closes the original.
func bufferBody(resp *http.Response) (*http.Response, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading bor response: %w", err)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}
