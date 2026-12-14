// Command chat is a reference chat agent in Go: it waits for operator
// messages and echoes them back. Run it as an agent's command:
//
//	go build -o /tmp/chat-agent ./examples/chat/go
//	agentctl agent create echo-go -- /tmp/chat-agent
//
// It uses the control client from this repository. Outside the repository,
// copy the few lines of Do (one JSON line out, one JSON line back over the
// Unix socket in AGENTCTL_CONTROL_URL); see docs/chat.md for the protocol.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
)

func answer(text string) string { return "echo: " + text }

func token() string {
	// read on every call: the token file changes when the operator rotates the token
	path := os.Getenv(control.TokenFileEnv)
	if d := os.Getenv("AGENTCTL_CREDENTIALS_DIR"); path == "" && d != "" {
		path = filepath.Join(d, control.TokenFile)
	}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return t
			}
		}
	}
	return os.Getenv("AGENTCTL_AGENT_TOKEN")
}

func main() {
	url := os.Getenv("AGENTCTL_CONTROL_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "AGENTCTL_CONTROL_URL is not set")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	after := "" // empty: resume from what the server already delivered
	for ctx.Err() == nil {
		resp, err := control.Do(ctx, url, control.Request{Type: "recv", Token: token(), After: after, Wait: "25s"}, 35*time.Second)
		if err != nil {
			if errors.Is(err, control.ErrUnauthorized) {
				fmt.Fprintln(os.Stderr, "unauthorized: the token is wrong or was revoked")
				os.Exit(1)
			}
			if ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "chat:", err)
				time.Sleep(2 * time.Second) // serve may be restarting
			}
			continue
		}
		if resp.Messages == nil {
			continue
		}
		for _, m := range *resp.Messages {
			if err := control.Send(url, token(), control.Request{Type: "send", Text: answer(m.Text)}, 10*time.Second); err != nil {
				fmt.Fprintln(os.Stderr, "chat: reply failed:", err)
			}
			after = m.ID // advance once the message has been handled
		}
	}
}
