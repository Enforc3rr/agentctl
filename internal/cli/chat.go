package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
)

const chatCursorFile = "chat-cursor"

func chatCmd() *cobra.Command {
	var msg string
	var wait time.Duration
	c := &cobra.Command{
		Use:   "chat AGENT",
		Short: "Talk to a running agent (needs agentctl serve running)",
		Long: `Opens a conversation with an agent through 'agentctl serve'. It prints the
history, then every line you type is sent to the agent and its replies are
printed as they arrive. Press Ctrl-D or Ctrl-C to leave.

With -m it sends one message and exits. Add --wait to wait for the agent's
first reply and print it (exit status 1 if none comes in time).

The agent reads your messages with 'agentctl inbox' (or the recv request, see
docs/chat.md) and answers with 'agentctl reply'. Conversations are stored on
this machine only, in .agentctl/chat/.`,
		Example: `  agentctl chat indexer
  agentctl chat indexer -m "status?" --wait 60s`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if msg != "" {
				return chatOnce(ctx, cmd, a, args[0], msg, wait)
			}
			if wait != 0 {
				return errors.New("--wait only works with -m")
			}
			return chatLive(ctx, cmd, a, args[0])
		},
	}
	c.Flags().StringVarP(&msg, "message", "m", "", "send this message and exit")
	c.Flags().DurationVar(&wait, "wait", 0, "with -m: wait up to this long for the agent's first reply and print it")
	return c
}

func chatOnce(ctx context.Context, cmd *cobra.Command, a *app.App, agent, text string, wait time.Duration) error {
	resp, err := a.ChatCall(ctx, control.Request{Type: "chat.send", Agent: agent, Text: text}, 0)
	if err != nil {
		return err
	}
	if wait <= 0 {
		return nil
	}
	deadline := time.Now().Add(wait)
	after := resp.ID
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("no reply from %s within %s", agent, wait)
		}
		w := min(left, control.MaxWait)
		r, err := a.ChatCall(ctx, control.Request{Type: "chat.history", Agent: agent, After: after}, w)
		if err != nil {
			return err
		}
		if r.Messages == nil {
			continue
		}
		var out []string
		for _, m := range *r.Messages {
			after = m.ID
			if m.From == control.FromAgent {
				out = append(out, m.Text)
			}
		}
		if len(out) > 0 {
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]any{"replies": out})
			}
			fmt.Fprintln(cmd.OutOrStdout(), strings.Join(out, "\n"))
			return nil
		}
	}
}

func formatMessage(agent string, m control.Message) string {
	who := agent
	if m.From == control.FromOperator {
		who = "you"
	}
	text := strings.ReplaceAll(m.Text, "\n", "\n    ")
	return fmt.Sprintf("%s  %s: %s", m.Time.Local().Format("15:04"), who, text)
}

func chatLive(ctx context.Context, cmd *cobra.Command, a *app.App, agent string) error {
	out := cmd.OutOrStdout()
	var mu sync.Mutex
	say := func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(out, format+"\n", args...)
	}
	hist, err := a.ChatCall(ctx, control.Request{Type: "chat.history", Agent: agent}, 0)
	if err != nil {
		return err
	}
	after := ""
	if hist.Messages != nil {
		for _, m := range *hist.Messages {
			say("%s", formatMessage(agent, m))
			after = m.ID
		}
	}
	say("-- chatting with %s; type a message and press enter, Ctrl-D to leave --", agent)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pollErr := make(chan error, 1)
	go func() {
		for ctx.Err() == nil {
			r, err := a.ChatCall(ctx, control.Request{Type: "chat.history", Agent: agent, After: after}, 25*time.Second)
			if err != nil {
				if ctx.Err() == nil {
					pollErr <- err
				}
				return
			}
			if r.Messages == nil {
				continue
			}
			for _, m := range *r.Messages {
				after = m.ID
				if m.From == control.FromAgent { // your own lines are already on screen
					say("%s", formatMessage(agent, m))
				}
			}
		}
	}()

	lines := make(chan string)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(cmd.InOrStdin())
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-pollErr:
			return err
		case l, ok := <-lines:
			if !ok {
				return nil
			}
			if strings.TrimSpace(l) == "" {
				continue
			}
			if _, err := a.ChatCall(ctx, control.Request{Type: "chat.send", Agent: agent, Text: l}, 0); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				say("! not sent: %v", err)
			}
		}
	}
}

// agentConn returns the control URL and token of the calling agent.
func agentConn() (url, tok string, err error) {
	url = os.Getenv("AGENTCTL_CONTROL_URL")
	if url == "" {
		return "", "", errors.New("AGENTCTL_CONTROL_URL is not set: this only works inside an agent started by `agentctl agent start` (local runtime)")
	}
	tok = agentToken()
	if tok == "" {
		return "", "", errors.New("no control token: AGENTCTL_AGENT_TOKEN is not set and there is no control-token file in AGENTCTL_CREDENTIALS_DIR")
	}
	return url, tok, nil
}

func cursorPath() (string, error) {
	dir := os.Getenv("AGENTCTL_CREDENTIALS_DIR")
	if dir == "" {
		return "", errors.New("AGENTCTL_CREDENTIALS_DIR is not set, so the last seen message cannot be remembered")
	}
	return filepath.Join(dir, chatCursorFile), nil
}

func inboxCmd() *cobra.Command {
	var wait time.Duration
	c := &cobra.Command{
		Use:   "inbox",
		Short: "From inside an agent: print new messages from the operator",
		Long: `Prints the messages the operator sent since the last call, oldest first, and
remembers the last one in the chat-cursor file in AGENTCTL_CREDENTIALS_DIR, so
each message is printed once. With --wait it holds until a message arrives or
the time is up (at most 30s); with nothing new it prints nothing and exits 0.
Plain output is the message texts, one message per paragraph; use --json for
one JSON object per line ({id, time, from, text}). Answer with 'agentctl reply'.`,
		Example: `  agentctl inbox --wait 25s
  agentctl inbox --json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if wait < 0 || wait > control.MaxWait {
				return fmt.Errorf("--wait must be between 0 and %s", control.MaxWait)
			}
			url, tok, err := agentConn()
			if err != nil {
				return err
			}
			cp, err := cursorPath()
			if err != nil {
				return err
			}
			b, _ := os.ReadFile(cp)
			after := strings.TrimSpace(string(b))
			req := control.Request{Type: "recv", Token: tok, After: after}
			if wait > 0 {
				req.Wait = wait.String()
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			resp, err := control.Do(ctx, url, req, wait+5*time.Second)
			if err != nil {
				return err
			}
			if resp.Messages == nil || len(*resp.Messages) == 0 {
				return nil
			}
			out := cmd.OutOrStdout()
			enc := json.NewEncoder(out)
			enc.SetEscapeHTML(false)
			for i, m := range *resp.Messages {
				if g.json {
					_ = enc.Encode(m)
				} else {
					if i > 0 {
						fmt.Fprintln(out)
					}
					fmt.Fprintln(out, m.Text)
				}
			}
			last := (*resp.Messages)[len(*resp.Messages)-1].ID
			return os.WriteFile(cp, []byte(last+"\n"), 0o600)
		},
	}
	c.Flags().DurationVar(&wait, "wait", 0, "wait up to this long (max 30s) for a message")
	return c
}

func replyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "reply TEXT",
		Short: "From inside an agent: send a message to the operator (- reads stdin)",
		Long: `Sends TEXT to the operator's chat. Pass - to read the message from standard
input. Messages are limited to 16 KiB; control characters other than newline
and tab are removed.`,
		Example: `  agentctl reply "done: 42 files indexed"
  my-tool | agentctl reply -`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := args[0]
			if text == "-" {
				b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4*control.MaxText))
				if err != nil {
					return err
				}
				text = string(b)
			}
			url, tok, err := agentConn()
			if err != nil {
				return err
			}
			return control.Send(url, tok, control.Request{Type: "send", Text: text}, 5*time.Second)
		},
	}
}
