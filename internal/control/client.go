package control

import (
	"bufio"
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
	sock, err := SocketFromURL(rawURL)
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", sock, timeout)
	if err != nil {
		return fmt.Errorf("cannot reach agentctl serve at %s (is `agentctl serve` running?): %w", sock, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(timeout))
	req.Token = token
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return err
	}
	line, err := bufio.NewReaderSize(c, 4096).ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("no answer from agentctl serve: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("bad answer from agentctl serve: %w", err)
	}
	if !resp.OK {
		if resp.Error == ErrUnauthorized.Error() {
			return fmt.Errorf("%w: %w", ErrRejected, ErrUnauthorized)
		}
		return fmt.Errorf("%w: %s", ErrRejected, resp.Error)
	}
	return nil
}
