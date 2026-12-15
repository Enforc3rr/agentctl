package cli

import (
	"bufio"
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
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// remoteCredsFlags are the flags of `agentctl creds` that only mean something
// on a machine joined with `agentctl join` (no workspace, no agent name).
type remoteCredsFlags struct {
	watch                  bool
	dir, agentDir, profile string
}

func (f *remoteCredsFlags) bind(c *cobra.Command) {
	c.Flags().BoolVar(&f.watch, "watch", false, "joined machine: keep fetching and rewriting the credential files before they expire, and remove them when stopped or revoked")
	c.Flags().StringVar(&f.dir, "dir", "", "joined machine: credentials folder (default: credentials/ next to the token file)")
	c.Flags().StringVar(&f.agentDir, "agent-dir", "", "joined machine: the folder `agentctl join` wrote; reads its agent.env for what the environment does not set (for credential_process)")
	c.Flags().StringVar(&f.profile, "profile", "", "joined machine, --format aws-credential-process: the AWS role (profile) to print")
}

// loadAgentEnv sets the variables of DIR/agent.env that the environment does
// not already set.
func loadAgentEnv(dir string) error {
	fh, err := os.Open(filepath.Join(dir, "agent.env"))
	if err != nil {
		return fmt.Errorf("cannot read agent.env in %s: %w", dir, err)
	}
	defer fh.Close()
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || !strings.HasPrefix(k, "AGENTCTL_") {
			continue
		}
		if n := len(v); n >= 2 && v[0] == '\'' && v[n-1] == '\'' {
			v = v[1 : n-1]
		}
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func runRemoteCreds(cmd *cobra.Command, mod, format string, write bool, f remoteCredsFlags) error {
	if f.agentDir != "" {
		if err := loadAgentEnv(f.agentDir); err != nil {
			return err
		}
	}
	if os.Getenv("AGENTCTL_CONTROL_URL") == "" {
		return errors.New("name an agent (`agentctl creds AGENT`, on the operator machine), or on a joined machine load agent.env or pass --agent-dir")
	}
	if g.json {
		format = "json"
	}
	out, errw := cmd.OutOrStdout(), cmd.ErrOrStderr()
	dir := f.dir
	if dir == "" {
		base := ""
		if tf := os.Getenv(control.TokenFileEnv); tf != "" {
			base = filepath.Dir(tf)
		} else if f.agentDir != "" {
			base = f.agentDir
		} else {
			return errors.New("cannot tell where to write: pass --dir, or set " + control.TokenFileEnv)
		}
		dir = filepath.Join(base, control.CredDirName)
	}
	if format == "aws-credential-process" {
		if f.watch || write {
			return errors.New("--format aws-credential-process prints and writes nothing to disk: drop --write and --watch")
		}
		c, err := control.FetchCreds(cmd.Context(), mod)
		if err != nil {
			return err
		}
		b, err := control.AWSCredentialProcess(c, f.profile)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(b))
		return nil
	}
	if f.watch {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		logf := func(format string, args ...any) {
			fmt.Fprintf(errw, time.Now().Format(time.RFC3339)+" "+format+"\n", args...)
		}
		err := control.SyncCreds(ctx, control.SyncOpts{Dir: dir, Module: mod, Logf: logf})
		if err == nil {
			fmt.Fprintln(errw, "stopped: credentials removed from "+dir)
		}
		return err
	}
	c, err := control.FetchCreds(cmd.Context(), mod)
	if err != nil {
		return err
	}
	env, err := control.WriteCreds(dir, c, len(c.Failed) > 0 || mod != "")
	if err != nil {
		return err
	}
	failed := func() error {
		if len(c.Failed) > 0 {
			return fmt.Errorf("%d binding(s) could not be issued: %s (the operator's audit log has the cause)", len(c.Failed), strings.Join(c.Failed, ", "))
		}
		return nil
	}
	if write {
		fmt.Fprintf(out, "Wrote credentials to %s\n", dir)
		return failed()
	}
	switch format {
	case "json":
		files := map[string]string{}
		for n := range c.Files {
			files[n] = ""
		}
		if err := printJSON(out, map[string]any{"env": env, "files": keys(files), "dir": dir, "expires": c.Expires, "roles": c.Roles, "failed": c.Failed}); err != nil {
			return err
		}
	case "dotenv":
		for _, k := range sortedKeys(env) {
			fmt.Fprintln(out, runtime.DotenvLine(k, env[k]))
		}
	default:
		for _, k := range sortedKeys(env) {
			fmt.Fprintf(out, "export %s=%s\n", k, shellQuote(env[k]))
		}
	}
	if c.Expires != nil {
		fmt.Fprintf(errw, "# expires %s\n", c.Expires.Format(time.RFC3339))
	}
	return failed()
}
