package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// ErrRejected marks an answer from the server that says no (bad token, bad
// request), as opposed to not reaching the server at all.
var ErrRejected = errors.New("rejected by agentctl serve")

// ErrUnauthorized is the server's answer to an unknown or revoked token.
var ErrUnauthorized = errors.New("unauthorized")

// Send sends one request to the control URL (unix:// or tls://) and returns the response.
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
	return DoPinned(ctx, rawURL, req, timeout, PinFromEnv)
}

// DoPinned is Do with the trust for a tls:// URL given by pin instead of the
// environment (`agentctl join` has no environment yet).
func DoPinned(ctx context.Context, rawURL string, req Request, timeout time.Duration, pin func() (Pin, error)) (Response, error) {
	var resp Response
	ep, err := ParseURL(rawURL)
	if err != nil {
		return resp, err
	}
	// An agent that keeps its token in a file can take a rotated token: say
	// so only when the file holds the token being sent, so the new one
	// replaces exactly that.
	rotFile := ""
	if req.Token != "" && req.Operator == "" && req.Join == "" {
		if f := os.Getenv(TokenFileEnv); f != "" {
			if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) == req.Token {
				rotFile, req.CanRotate = f, true
			}
		}
	}
	c, err := dial(ctx, ep, timeout, pin)
	if err != nil {
		return resp, err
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
	// Only over a pinned tls connection or the local socket, and only a token
	// of the right shape: nothing else may touch the token file.
	if resp.Rotate != "" && rotFile != "" && (ep.TLS || ep.Network == "unix") && validTokenFormat(resp.Rotate) {
		storeRotated(rotFile, req.Token, resp.Rotate)
	}
	if !resp.OK {
		if resp.Error == ErrUnauthorized.Error() {
			return resp, fmt.Errorf("%w: %w", ErrRejected, ErrUnauthorized)
		}
		return resp, fmt.Errorf("%w: %s", ErrRejected, resp.Error)
	}
	return resp, nil
}

// storeRotated replaces the token file with the rotated token, atomically
// (the writer rotation uses everywhere), unless the file no longer holds the
// token that was sent: then another process already stored a newer one. A
// failure leaves the old token in place, which serve keeps accepting for the
// grace period and hands the rotation out again for.
func storeRotated(file, sent, rotated string) {
	b, err := os.ReadFile(file)
	if err == nil && strings.TrimSpace(string(b)) != sent {
		return
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := WriteFileAtomic(file, []byte(rotated+"\n"), mode); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not store the rotated control token in %s (the old one keeps working for a while): %v\n", file, err)
	}
}

func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
