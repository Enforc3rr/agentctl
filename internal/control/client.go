package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

// ErrRejected marks an answer from the server that says no (bad token, bad
// request), as opposed to not reaching the server at all.
var ErrRejected = errors.New("rejected by agentctl serve")

// ErrUnauthorized is the server's answer to an unknown or revoked token.
var ErrUnauthorized = errors.New("unauthorized")

// Send sends one request over the socket in rawURL and returns the response.
// The token is never included in errors.
func Send(rawURL, token string, req Request, timeout time.Duration) error {
	req.Token = token
	_, err := Do(context.Background(), rawURL, req, timeout)
	return err
}

// Do sends req (which carries its own token) and returns the answer. timeout
// bounds connecting and the exchange; for a long poll add the wait to it.
// Cancelling ctx abandons the call. A "no" from the server is an error
// wrapping ErrRejected.
func Do(ctx context.Context, rawURL string, req Request, timeout time.Duration) (Response, error) {
	var resp Response
	sock, err := SocketFromURL(rawURL)
	if err != nil {
		return resp, err
	}
	d := net.Dialer{Timeout: timeout}
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return resp, fmt.Errorf("cannot reach agentctl serve at %s (is `agentctl serve` running?): %w", sock, err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(timeout))
	enc := json.NewEncoder(c)
	enc.SetEscapeHTML(false) // < > & stay one byte, not six
	if err := enc.Encode(req); err != nil {
		return resp, ctxErr(ctx, err)
	}
	line, err := bufio.NewReaderSize(c, 4096).ReadBytes('\n')
	if err != nil {
		return resp, ctxErr(ctx, fmt.Errorf("no answer from agentctl serve: %w", err))
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return resp, fmt.Errorf("bad answer from agentctl serve: %w", err)
	}
	if !resp.OK {
		if resp.Error == ErrUnauthorized.Error() {
			return resp, fmt.Errorf("%w: %w", ErrRejected, ErrUnauthorized)
		}
		return resp, fmt.Errorf("%w: %s", ErrRejected, resp.Error)
	}
	return resp, nil
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
