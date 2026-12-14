package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/control"
)

func serveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the control server that agents clock in to",
		Long: `Listens on a Unix socket in the workspace's .agentctl folder (control.sock,
mode 0600), records the heartbeats that agents send with 'agentctl heartbeat' and
carries chat messages between you and your agents ('agentctl chat').
Only one server runs per workspace. Stop it with Ctrl-C or SIGTERM.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if _, err := a.Load(); err != nil { // fail early if the state is unreadable
				return err
			}
			if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
				return err
			}
			srv := control.NewServer(a.ControlSocket(), a.ControlTokens(), a.HeartbeatStore(), func(id string) error {
				err := a.RecordFirstClockIn(id)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not audit first clock-in (will retry on the next heartbeat): %v\n", err)
				}
				return err
			})
			srv.Lock = a.ServeLock
			ln, err := srv.Listen()
			if err != nil {
				return err
			}
			// The operator token lets `agentctl chat` and the TUI talk to
			// agents; only its hash stays in memory and the file goes away
			// with the server.
			opTok, err := control.NewOperatorToken(a.OperatorTokenPath())
			if err != nil {
				ln.Close()
				return err
			}
			defer os.Remove(a.OperatorTokenPath())
			srv.EnableChat(a.ChatStore(), control.HashToken(opTok), a.ResolveAgentID)
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := a.ControlTokens().Prune(); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not drop expired tokens: %v\n", err)
			}
			go func() {
				t := time.NewTicker(a.WS.HeartbeatInterval())
				defer t.Stop()
				for {
					if err := a.CheckSilence(); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: silence check failed (will retry): %v\n", err)
					}
					select {
					case <-ctx.Done():
						return
					case <-t.C:
					}
				}
			}()
			fmt.Fprintf(cmd.ErrOrStderr(), "agentctl serve: listening on %s\n", srv.Socket)
			return srv.Serve(ctx, ln)
		},
	}
}

func heartbeatCmd() *cobra.Command {
	var state, task string
	var every time.Duration
	c := &cobra.Command{
		Use:   "heartbeat",
		Short: "Clock in from inside an agent (needs agentctl serve running)",
		Long: `Sends a heartbeat to 'agentctl serve'. Run it from an agent started by agentctl:
it reads AGENTCTL_CONTROL_URL and the agent's token (the file in AGENTCTL_AGENT_TOKEN_FILE, or the control-token file in
AGENTCTL_CREDENTIALS_DIR, else AGENTCTL_AGENT_TOKEN). With --every it keeps
sending until killed. It never needs the workspace or the state.`,
		Example: `  agentctl heartbeat --state working --task "indexing repo"
  agentctl heartbeat --every 30s --task "waiting for jobs" --state idle`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !control.ValidState(state) {
				return fmt.Errorf("--state must be idle, working or blocked")
			}
			url := os.Getenv("AGENTCTL_CONTROL_URL")
			if url == "" {
				return errors.New("AGENTCTL_CONTROL_URL is not set: heartbeat only works inside an agent started by `agentctl agent start` (local runtime)")
			}
			send := func() error {
				tok := agentToken()
				if tok == "" {
					return errors.New("no control token: AGENTCTL_AGENT_TOKEN is not set and there is no control-token file in AGENTCTL_CREDENTIALS_DIR")
				}
				return control.Send(url, tok, control.Request{Type: "heartbeat", State: state, Task: task}, 5*time.Second)
			}
			if every <= 0 {
				return send()
			}
			// With --every, only a wrong token ends the loop: serve may not be
			// up yet, or may restart, and the heartbeat resumes when it is back.
			report := func(err error) error {
				if errors.Is(err, control.ErrUnauthorized) {
					return err
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "%s  heartbeat failed: %v\n", time.Now().Format(time.TimeOnly), err)
				return nil
			}
			if err := send(); err != nil {
				if err := report(err); err != nil {
					return err
				}
			}
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-t.C:
					if err := send(); err != nil {
						if err := report(err); err != nil {
							return err // the token is wrong or revoked: retrying cannot help
						}
					}
				}
			}
		},
	}
	c.Flags().StringVar(&state, "state", control.StateWorking, "idle, working or blocked")
	c.Flags().StringVar(&task, "task", "", "what the agent is doing (shortened to 200 characters)")
	c.Flags().DurationVar(&every, "every", 0, "keep sending at this interval until killed")
	return c
}

// agentToken reads the token file on every call, so a rotated token is
// picked up without a restart: AGENTCTL_AGENT_TOKEN_FILE, else the
// control-token file in AGENTCTL_CREDENTIALS_DIR. The environment copy made
// at start is only the fallback when there is no file.
func agentToken() string {
	path := os.Getenv(control.TokenFileEnv)
	if path == "" {
		if dir := os.Getenv("AGENTCTL_CREDENTIALS_DIR"); dir != "" {
			path = filepath.Join(dir, control.TokenFile)
		}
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
