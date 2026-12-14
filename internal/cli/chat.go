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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
)

func chatCmd() *cobra.Command {
	var msg string
	var wait time.Duration
	c := &cobra.Command{
		Use:   "chat AGENT",
		Short: "Talk to a running agent (needs agentctl serve running)",
		Long: `Opens a conversation with an agent through 'agentctl serve'. It prints the
history, then every line you type is sent to the agent and its replies are
printed as they arrive. Press Ctrl-D or Ctrl-C to leave. When input ends (Ctrl-D,
or piped input) while a reply is still outstanding, it waits for it, up to
--wait (default 60s).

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
			if cmd.Flags().Changed("message") {
				text, err := checkText(msg)
				if err != nil {
					return err
				}
				return chatOnce(ctx, cmd, a, args[0], text, wait)
			}
			if wait == 0 {
				wait = time.Minute
			}
			return chatLive(ctx, cmd, a, args[0], wait)
		},
	}
	c.Flags().StringVarP(&msg, "message", "m", "", "send this message and exit")
	c.Flags().DurationVar(&wait, "wait", 0, "with -m: wait up to this long for the agent's first reply and print it; interactive (default 60s): how long to wait for an outstanding reply after input ends")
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
		if r.Reset {
			after = ""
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

func chatLive(ctx context.Context, cmd *cobra.Command, a *app.App, agent string, wait time.Duration) error {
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
	// pending is the id of the last line sent that no agent message has
	// answered yet (0: nothing outstanding); answered pokes the main loop.
	var pending int
	answered := make(chan struct{}, 1)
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
			if r.Reset { // the conversation was replaced under us: start over from it
				after = ""
			}
			if r.Messages == nil {
				continue
			}
			for _, m := range *r.Messages {
				after = m.ID
				if m.From == control.FromAgent { // your own lines are already on screen
					say("%s", formatMessage(agent, m))
					mu.Lock()
					if n, _ := strconv.Atoi(m.ID); n > pending {
						pending = 0
					}
					mu.Unlock()
					select {
					case answered <- struct{}{}:
					default:
					}
				}
			}
		}
	}()

	type input struct {
		line string
		err  error
	}
	lines := make(chan input)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(cmd.InOrStdin())
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			lines <- input{line: sc.Text()}
		}
		if err := sc.Err(); err != nil {
			lines <- input{err: err}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-pollErr:
			return err
		case in, ok := <-lines:
			if !ok {
				return awaitReply(ctx, say, &mu, &pending, answered, pollErr, wait)
			}
			if in.err != nil {
				return fmt.Errorf("reading input: %w", in.err)
			}
			if strings.TrimSpace(in.line) == "" {
				continue
			}
			text, err := checkText(in.line)
			if err == nil {
				var r control.Response
				if r, err = a.ChatCall(ctx, control.Request{Type: "chat.send", Agent: agent, Text: text}, 0); err == nil {
					n, _ := strconv.Atoi(r.ID)
					mu.Lock()
					pending = n
					mu.Unlock()
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				say("! not sent: %v", err)
			}
		}
	}
}

// awaitReply is what happens when input ends: if a sent line is still
// unanswered, wait for the agent (up to wait) before leaving, so piped use
// such as `echo hi | agentctl chat x` shows the reply.
func awaitReply(ctx context.Context, say func(string, ...any), mu *sync.Mutex, pending *int, answered <-chan struct{}, pollErr <-chan error, wait time.Duration) error {
	open := func() bool { mu.Lock(); defer mu.Unlock(); return *pending != 0 }
	if !open() {
		return nil
	}
	say("-- waiting up to %s for a reply (Ctrl-C to leave) --", wait)
	t := time.NewTimer(wait)
	defer t.Stop()
	for open() {
		select {
		case <-answered:
		case <-t.C:
			return nil
		case err := <-pollErr:
			return err
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// checkText cleans a message the way the server will and refuses an empty or
// over-long one with a clear error.
func checkText(s string) (string, error) {
	s = control.CleanText(s)
	if s == "" {
		return "", control.ErrEmpty
	}
	if len(s) > control.MaxText {
		return "", control.ErrTooLong
	}
	return s, nil
}

// agentConn returns the control URL and token of the calling agent.
func agentConn() (url, tok string, err error) {
	url = os.Getenv("AGENTCTL_CONTROL_URL")
	if url == "" {
		return "", "", errors.New("AGENTCTL_CONTROL_URL is not set: this only works inside an agent started by `agentctl agent start` (local runtime)")
	}
	tok, err = agentToken()
	if err != nil {
		return "", "", err
	}
	if tok == "" {
		return "", "", errors.New("no control token: AGENTCTL_AGENT_TOKEN is not set and there is no control-token file in AGENTCTL_CREDENTIALS_DIR")
	}
	return url, tok, nil
}

func inboxCmd() *cobra.Command {
	var wait time.Duration
	c := &cobra.Command{
		Use:   "inbox",
		Short: "From inside an agent: print new messages from the operator",
		Long: `Prints the messages the operator sent since the last call, oldest first. The
server remembers how far this agent has been served, so each message is
printed once and nothing is stored in the agent's credentials folder (a
refresh, stop or unbind never replays old messages). A message is counted as
served when it is printed, so one lost to a crash right after is not repeated.
With --wait it holds until a message arrives or the time is up (at most
30s); with nothing new it prints nothing and exits 0. Plain output is the
message texts, one message per paragraph; use --json for one JSON object per
line ({id, time, from, text}). Answer with 'agentctl reply'.`,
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
			req := control.Request{Type: "recv", Token: tok}
			if wait > 0 {
				req.Wait = wait.String()
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			resp, err := control.Do(ctx, url, req, wait+5*time.Second)
			if err != nil {
				return err
			}
			if resp.Messages == nil {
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
			return nil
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
			text, err := checkText(text)
			if err != nil {
				return err
			}
			url, tok, err := agentConn()
			if err != nil {
				return err
			}
			return control.Send(url, tok, control.Request{Type: "send", Text: text}, 5*time.Second)
		},
	}
}
