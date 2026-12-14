package cli

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/model"
)

func joinCmd() *cobra.Command {
	var token, fp, caFile, dir string
	var force bool
	c := &cobra.Command{
		Use:   "join URL --token TOKEN (--ca-sha256 FP | --ca FILE)",
		Short: "Join this machine to an operator's agentctl serve as a remote agent",
		Long: `Run on the remote machine, with the command that 'agentctl agent enroll'
printed on the operator's machine. It connects to tls://HOST:PORT trusting only
the CA you pin (the SHA-256 fingerprint, or the CA certificate in a file),
exchanges the one-time join token for a control token and writes into DIR:

  control-token   the control token (mode 0600)
  control-ca.pem  the pinned CA certificate
  agent.env       AGENTCTL_CONTROL_URL, AGENTCTL_CONTROL_CA, AGENTCTL_AGENT_TOKEN_FILE

DIR defaults to the user config folder: agentctl/agents/<agent name>. It needs
no workspace. Afterwards load agent.env and use 'agentctl heartbeat', 'inbox'
and 'reply'. The join token works once; a refused or replayed token says only
that it is invalid or expired. Joining replaces any control token the agent
already had. An existing token file is never overwritten without --force.`,
		Example: `  agentctl join tls://hub.example.com:7443 --token 3f9c... --ca-sha256 15:a3:...
  agentctl join tls://hub.example.com:7443 --token 3f9c... --ca control-ca.pem --dir ~/agent`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if token == "" {
				return errors.New("--token is required")
			}
			if (fp == "") == (caFile == "") {
				return errors.New("give exactly one of --ca-sha256 (the CA fingerprint) and --ca (the CA certificate file): the CA is what makes this connection safe")
			}
			ep, err := control.ParseURL(args[0])
			if err != nil {
				return err
			}
			if !ep.TLS {
				return errors.New("join needs a tls://host:port URL")
			}
			pin, err := control.NewPin(caFile, fp)
			if err != nil {
				return err
			}
			if dir != "" {
				if dir, err = filepath.Abs(dir); err != nil {
					return err
				}
				if err := checkNoToken(dir, force); err != nil {
					return err
				}
			}
			var chain []*x509.Certificate
			pin.Verified = func(c []*x509.Certificate) { chain = c }
			resp, err := control.DoPinned(context.Background(), args[0], control.Request{Type: "join", Join: token}, 15*time.Second, func() (control.Pin, error) { return pin, nil })
			if err != nil {
				return err
			}
			if resp.Token == "" {
				return errors.New("agentctl serve did not return a token")
			}
			// The name is the server's word and becomes a folder name.
			if err := model.ValidName(resp.Agent); err != nil {
				return fmt.Errorf("agentctl serve sent an unusable agent name: %w", err)
			}
			explicit := dir != ""
			if !explicit {
				base, err := os.UserConfigDir()
				if err != nil {
					return fmt.Errorf("no user config folder (%v): pass --dir", err)
				}
				dir = filepath.Join(base, "agentctl", "agents", resp.Agent)
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			tokFile := filepath.Join(dir, control.TokenFile)
			if !explicit && !force {
				if _, err := os.Stat(tokFile); err == nil {
					// The join token is spent: keep the new control token rather than lose it.
					alt := tokFile + ".new"
					if werr := control.WriteFileAtomic(alt, []byte(resp.Token+"\n"), 0o600); werr != nil {
						return werr
					}
					return fmt.Errorf("%s already exists and was not overwritten. The join worked, and the new control token is in %s: move it over %s (or run `agentctl join ... --force` with a new `agent enroll`)", tokFile, alt, tokFile)
				}
			}
			caPEM, err := pinnedPEM(pin, caFile, chain)
			if err != nil {
				return err
			}
			caOut := filepath.Join(dir, control.CAFile)
			envFile := filepath.Join(dir, "agent.env")
			if err := control.WriteFileAtomic(tokFile, []byte(resp.Token+"\n"), 0o600); err != nil {
				return err
			}
			if err := control.WriteFileAtomic(caOut, caPEM, 0o644); err != nil {
				return err
			}
			env := fmt.Sprintf("AGENTCTL_CONTROL_URL=%s\nAGENTCTL_CONTROL_CA=%s\n%s=%s\n",
				app.ShellQuote(args[0]), app.ShellQuote(caOut), control.TokenFileEnv, app.ShellQuote(tokFile))
			if err := control.WriteFileAtomic(envFile, []byte(env), 0o644); err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Joined as agent %s. Wrote %s, %s and %s.\n", resp.Agent, tokFile, caOut, envFile)
			if goruntime.GOOS == "windows" {
				fmt.Fprintf(w, "Use it (PowerShell):\n  $env:AGENTCTL_CONTROL_URL='%s'; $env:AGENTCTL_CONTROL_CA='%s'; $env:%s='%s'; agentctl heartbeat --state working\n", args[0], caOut, control.TokenFileEnv, tokFile)
			} else {
				fmt.Fprintf(w, "Use it:\n  set -a; . %s; set +a; agentctl heartbeat --state working\nthen `agentctl inbox` and `agentctl reply` work the same way (see docs/remote-agents.md).\n", app.ShellQuote(envFile))
			}
			return nil
		},
	}
	c.Flags().StringVar(&token, "token", "", "the one-time join token from `agentctl agent enroll`")
	c.Flags().StringVar(&fp, "ca-sha256", "", "SHA-256 fingerprint of the CA certificate (from the operator, over a channel you trust)")
	c.Flags().StringVar(&caFile, "ca", "", "the CA certificate (PEM file, `agentctl serve ca`) to trust")
	c.Flags().StringVar(&dir, "dir", "", "where to write the token and settings (default: user config folder, agentctl/agents/NAME)")
	c.Flags().BoolVar(&force, "force", false, "overwrite an existing control token in DIR")
	return c
}

// checkNoToken refuses to go on when dir already holds a control token.
func checkNoToken(dir string, force bool) error {
	if force {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, control.TokenFile)); err == nil {
		return fmt.Errorf("%s already holds a control token: not overwriting it (use --force to replace it)", dir)
	}
	return nil
}

// pinnedPEM is the certificate to keep for later requests: the CA file as
// given, or the certificate the fingerprint named, taken from the chain the
// server sent once it passed the pin.
func pinnedPEM(pin control.Pin, caFile string, chain []*x509.Certificate) ([]byte, error) {
	if caFile != "" {
		b, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		return b, nil
	}
	for _, c := range chain {
		if strings.EqualFold(strings.ReplaceAll(control.Fingerprint(c), ":", ""), pin.Fingerprint) {
			return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}), nil
		}
	}
	return nil, errors.New("the server's chain did not contain the pinned certificate")
}
