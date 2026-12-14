package cli

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
)

func serveCmd() *cobra.Command {
	var listen, certFile, keyFile, caFile string
	var tlsHosts []string
	c := &cobra.Command{
		Use:   "serve",
		Short: "Run the control server that agents clock in to",
		Long: `Listens on a Unix socket in the workspace's .agentctl folder (control.sock,
mode 0600), records the heartbeats that agents send with 'agentctl heartbeat' and
carries chat messages between you and your agents ('agentctl chat').
Only one server runs per workspace. Stop it with Ctrl-C or SIGTERM.

With --listen ADDR (or control.listen in agentctl.yaml) it also listens on a
TCP port with TLS 1.3, for agents in Docker containers and on other machines.
The listener serves agent requests only (heartbeat, inbox, reply) and the
one-time join of remote agents ('agentctl agent enroll', 'agentctl join'); the
operator (chat, TUI) stays on the local socket. The certificate comes from a
private CA that serve creates in .agentctl/tls, or from --tls-cert and
--tls-key. Clients pin the CA: 'agentctl serve ca' prints it.
See docs/remote-agents.md.`,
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
			srv.JoinCheck = a.JoinCheck
			srv.JoinAudit = a.RecordJoin
			srv.Grace = func() time.Duration { return a.WS.LiveClockIn().GraceDuration() }
			if a.WS.IgnoredControl() {
				fmt.Fprintln(cmd.ErrOrStderr(), "warning: agentctl.yaml has a `control` section; it is ignored because opening a port is a per-machine decision. Use `agentctl config set control.listen ADDR` or `serve --listen` on this machine.")
			}
			cc := a.WS.LiveControl()
			addr := listen
			if addr == "" {
				addr = cc.Listen
			}
			if certFile == "" && keyFile == "" && caFile == "" {
				certFile, keyFile, caFile = cc.TLSCert, cc.TLSKey, cc.TLSCA
			}
			var banner string
			if addr != "" {
				var tl net.Listener
				if tl, banner, err = networkListener(a, addr, certFile, keyFile, caFile, tlsHosts); err != nil {
					return err
				}
				srv.Remote = tl
				srv.Logf = func(f string, args ...any) { fmt.Fprintf(cmd.ErrOrStderr(), f+"\n", args...) }
			} else if len(tlsHosts) > 0 || listen == "" && (certFile != "" || keyFile != "" || caFile != "") && cc.TLSCert == "" {
				return errors.New("--tls-cert, --tls-key, --tls-ca and --tls-host need --listen (or `agentctl config set control.listen`)")
			}
			ln, err := srv.Listen()
			if err != nil {
				if srv.Remote != nil {
					srv.Remote.Close()
				}
				return err
			}
			// The operator token lets `agentctl chat` and the TUI talk to
			// agents; only its hash stays in memory and the file goes away
			// with the server.
			opTok, err := control.NewOperatorToken(a.OperatorTokenPath())
			if err != nil {
				ln.Close()
				if srv.Remote != nil {
					srv.Remote.Close()
				}
				return err
			}
			defer os.Remove(a.OperatorTokenPath())
			srv.EnableChat(a.ChatStore(), control.HashToken(opTok), a.ResolveAgentID)
			parent := cmd.Context()
			if parent == nil {
				parent = context.Background()
			}
			ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := a.ControlTokens().Prune(); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not drop expired tokens: %v\n", err)
			}
			a.ServeStart = time.Now()
			go func() {
				for {
					if err := a.CheckSilence(); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: silence check failed (will retry): %v\n", err)
					}
					// the interval is read afresh, so `config set clock_in.interval` applies
					select {
					case <-ctx.Done():
						return
					case <-time.After(a.WS.LiveClockIn().IntervalDuration()):
					}
				}
			}()
			fmt.Fprintf(cmd.ErrOrStderr(), "agentctl serve: listening on %s\n", srv.Socket)
			if banner != "" {
				fmt.Fprintln(cmd.ErrOrStderr(), banner)
			}
			return srv.Serve(ctx, ln)
		},
	}
	c.Flags().StringVar(&listen, "listen", "", "also listen on this TCP address with TLS 1.3, e.g. :7443 (default: control.listen, else off)")
	c.Flags().StringSliceVar(&tlsHosts, "tls-host", nil, "extra name for the server certificate (repeatable; also control.tls_hosts)")
	c.Flags().StringVar(&certFile, "tls-cert", "", "use this certificate (PEM) instead of the generated one; needs --tls-key and --tls-ca")
	c.Flags().StringVar(&keyFile, "tls-key", "", "private key for --tls-cert")
	c.Flags().StringVar(&caFile, "tls-ca", "", "the CA certificate (PEM) that signed --tls-cert; clients and docker agents pin it")
	c.AddCommand(serveCACmd())
	return c
}

// networkListener opens the TLS listener on addr and returns a one-line
// description. Without --tls-cert it creates (or renews) the CA and server
// certificate first, so a problem shows before serve starts.
func networkListener(a *app.App, addr, certFile, keyFile, caFile string, hosts []string) (net.Listener, string, error) {
	if err := control.CheckListenAddr(addr); err != nil {
		return nil, "", fmt.Errorf("--listen: %w", err)
	}
	var get func() (*tls.Certificate, error)
	var desc string
	switch {
	case certFile != "" || keyFile != "" || caFile != "":
		if certFile == "" || keyFile == "" || caFile == "" {
			return nil, "", errors.New("--tls-cert, --tls-key and --tls-ca go together (clients and docker agents pin the CA that signed the certificate)")
		}
		g, caPEM, err := control.StaticCertificate(certFile, keyFile, caFile)
		if err != nil {
			return nil, "", err
		}
		cas, _ := control.ParseCerts(caPEM)
		get, desc = g, "your certificate "+certFile+" (not renewed by agentctl), CA sha256:"+control.Fingerprint(cas[0])
	default:
		cs := a.CertStore(hosts...)
		if _, err := cs.Certificate(); err != nil {
			return nil, "", fmt.Errorf("could not prepare the TLS certificate: %w", err)
		}
		info, err := cs.Info()
		if err != nil {
			return nil, "", err
		}
		get, desc = cs.Certificate, "CA sha256:"+info.Fingerprint+" (print it with `agentctl serve ca`)"
	}
	tl, err := tls.Listen("tcp", addr, control.ServerConfig(get))
	if err != nil {
		return nil, "", err
	}
	line := "agentctl serve: listening on tls://" + tl.Addr().String() + " (TLS 1.3, agent requests only), " + desc
	if control.Unspecified(addr) {
		line += "\nwarning: " + addr + " listens on every network interface. Restrict who can reach this port with a firewall (docs/remote-agents.md), or bind one address, e.g. the docker bridge address."
	}
	return tl, line, nil
}

func serveCACmd() *cobra.Command {
	var fpOnly bool
	var caFile string
	c := &cobra.Command{
		Use:   "ca",
		Short: "Print the CA certificate and fingerprint that remote clients pin",
		Long: `Creates the private CA in .agentctl/tls if there is none yet, then prints the
CA certificate (PEM) on stdout and its SHA-256 fingerprint on stderr. Copy the PEM
to the remote machine and set AGENTCTL_CONTROL_CA to its path, or set
AGENTCTL_CONTROL_CA_SHA256 to the fingerprint. Only the certificate is printed:
the CA key never leaves .agentctl/tls. With --fingerprint only the
fingerprint is printed, on stdout.`,
		Example: `  agentctl serve ca > control-ca.pem
  agentctl serve ca --fingerprint`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(a.WS.LocalPath(), 0o700); err != nil {
				return err
			}
			pem, err := a.ControlCAPEM(caFile)
			if err != nil {
				return err
			}
			cas, err := control.ParseCerts(pem)
			if err != nil {
				return err
			}
			ca := cas[0]
			if fpOnly {
				fmt.Fprintln(cmd.OutOrStdout(), control.Fingerprint(ca))
				return nil
			}
			fmt.Fprint(cmd.OutOrStdout(), string(pem))
			fmt.Fprintf(cmd.ErrOrStderr(), "SHA-256 fingerprint: %s\n", control.Fingerprint(ca))
			return nil
		},
	}
	c.Flags().StringVar(&caFile, "tls-ca", "", "print this CA (the one that signed your --tls-cert) instead of the generated one")
	c.Flags().BoolVar(&fpOnly, "fingerprint", false, "print only the SHA-256 fingerprint")
	return c
}

func heartbeatCmd() *cobra.Command {
	var state, task string
	var every time.Duration
	c := &cobra.Command{
		Use:   "heartbeat",
		Short: "Clock in from inside an agent (needs agentctl serve running)",
		Long: `Sends a heartbeat to 'agentctl serve'. Run it from an agent started by agentctl:
it reads AGENTCTL_CONTROL_URL (a unix:// socket, or tls://host:port with the CA pinned by
AGENTCTL_CONTROL_CA or AGENTCTL_CONTROL_CA_SHA256) and the agent's token (the file in AGENTCTL_AGENT_TOKEN_FILE, or the control-token file in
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
				tok, err := agentToken()
				if err != nil {
					return err
				}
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
				if errors.Is(err, control.ErrUnauthorized) || errors.Is(err, control.ErrNoPin) {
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

// agentToken is control.AgentToken for the agent-side commands.
func agentToken() (string, error) { return control.AgentToken() }

// agentTokenOrEmpty is for the supervisor: a token problem becomes an empty
// token, which the server rejects and the supervisor reports.
func agentTokenOrEmpty() string { t, _ := control.AgentToken(); return t }
