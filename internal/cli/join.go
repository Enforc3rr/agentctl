package cli

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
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
	var token, tokenFile, fp, caFile, dir string
	var tokenStdin bool
	var force bool
	c := &cobra.Command{
		Use:   "join URL (--ca-sha256 FP | --ca FILE)",
		Short: "Join this machine to an operator's agentctl serve as a remote agent",
		Long: `Run on the remote machine, with the command that 'agentctl agent enroll'
printed on the operator's machine. The one-time join token is read from
AGENTCTL_JOIN_TOKEN, --token-file or --token-stdin (--token works but shows in
shell history and the process list). It connects to tls://HOST:PORT trusting only
the CA you pin (the SHA-256 fingerprint, or the CA certificate in a file),
exchanges the one-time join token for a control token and writes into DIR:

  control-token   the control token (mode 0600)
  control-ca.pem  the pinned CA certificate (not secret, 0600 anyway)
  agent.env       AGENTCTL_CONTROL_URL, AGENTCTL_CONTROL_CA, AGENTCTL_AGENT_TOKEN_FILE

DIR defaults to the user config folder: agentctl/agents/<agent name>. It needs
no workspace. Afterwards load agent.env and use 'agentctl heartbeat', 'inbox'
and 'reply'. The join token works once; a refused or replayed token says only
that it is invalid or expired. Joining replaces any control token the agent
already had. An existing token file is never overwritten without --force.`,
		Example: `  AGENTCTL_JOIN_TOKEN=3f9c... agentctl join tls://hub.example.com:7443 --ca-sha256 15:a3:...
  agentctl join tls://hub.example.com:7443 --token-file join.txt --ca control-ca.pem --dir ~/agent`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			token, err := joinToken(cmd, token, tokenFile, tokenStdin)
			if err != nil {
				return err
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
			_ = os.Chmod(dir, 0o700) // an existing, looser folder is tightened
			tokFile := filepath.Join(dir, control.TokenFile)
			caOut := filepath.Join(dir, control.CAFile)
			envFile := filepath.Join(dir, "agent.env")
			// The control token goes to disk first (temp file, rename): the
			// join token is spent, so nothing after this may lose it.
			if !explicit && !force {
				if _, err := os.Stat(tokFile); err == nil {
					alt := tokFile + ".new"
					if werr := control.WriteFileAtomic(alt, []byte(resp.Token+"\n"), 0o600); werr != nil {
						return werr
					}
					return fmt.Errorf("%s already exists and was not overwritten. The join worked, and the new control token is in %s: move it over %s to use it (the old token no longer works)", tokFile, alt, tokFile)
				}
			}
			if err := control.WriteFileAtomic(tokFile, []byte(resp.Token+"\n"), 0o600); err != nil {
				return err
			}
			_ = os.Remove(tokFile + ".new") // a leftover from an earlier refused join
			fail := func(err error) error {
				return fmt.Errorf("the join worked and the control token is saved in %s, but: %w", tokFile, err)
			}
			caPEM, err := pinnedPEM(pin, caFile, chain)
			if err != nil {
				return fail(err)
			}
			if err := control.WriteFileAtomic(caOut, caPEM, 0o600); err != nil {
				return fail(err)
			}
			env := fmt.Sprintf("AGENTCTL_CONTROL_URL=%s\nAGENTCTL_CONTROL_CA=%s\n%s=%s\n",
				app.ShellQuote(args[0]), app.ShellQuote(caOut), control.TokenFileEnv, app.ShellQuote(tokFile))
			if err := control.WriteFileAtomic(envFile, []byte(env), 0o600); err != nil {
				return fail(err)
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
	c.Flags().StringVar(&token, "token", "", "the join token (discouraged: it shows in shell history and `ps`; use AGENTCTL_JOIN_TOKEN, --token-file or --token-stdin)")
	c.Flags().StringVar(&tokenFile, "token-file", "", "read the join token from this file")
	c.Flags().BoolVar(&tokenStdin, "token-stdin", false, "read the join token from standard input")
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

// joinToken gets the join token from exactly one source: --token-file,
// --token-stdin, AGENTCTL_JOIN_TOKEN or (discouraged) --token, which ends up
// in shell history and in the process list.
func joinToken(cmd *cobra.Command, flag, file string, stdin bool) (string, error) {
	n := 0
	for _, set := range []bool{flag != "", file != "", stdin} {
		if set {
			n++
		}
	}
	if n > 1 {
		return "", errors.New("give the join token one way only: --token-file, --token-stdin, AGENTCTL_JOIN_TOKEN or --token")
	}
	var tok string
	switch {
	case flag != "":
		fmt.Fprintln(cmd.ErrOrStderr(), "warning: --token puts the join token in your shell history and in the process list; prefer --token-file, --token-stdin or AGENTCTL_JOIN_TOKEN")
		tok = flag
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		tok = string(b)
	case stdin:
		b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4096))
		if err != nil {
			return "", err
		}
		tok = string(b)
	default:
		tok = os.Getenv(joinTokenEnv)
	}
	if tok = strings.TrimSpace(tok); tok == "" {
		return "", errors.New("no join token: set AGENTCTL_JOIN_TOKEN (the command from `agentctl agent enroll` does), or use --token-file or --token-stdin")
	}
	return tok, nil
}

const joinTokenEnv = "AGENTCTL_JOIN_TOKEN"
