package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// designBackendFn picks the backend; tests replace it.
var designBackendFn = app.DesignBackend

// designEditFn lets the user edit text; tests replace it. The default opens
// $VISUAL or $EDITOR on a private temp file.
var designEditFn = func(text string) (string, error) {
	ed := os.Getenv("VISUAL")
	if ed == "" {
		ed = os.Getenv("EDITOR")
	}
	if ed == "" {
		return "", errors.New("set $EDITOR to edit a proposal")
	}
	f, err := os.CreateTemp("", "agentctl-role-*.yaml")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	f.WriteString(text)
	f.Close()
	parts := strings.Fields(ed)
	c := exec.Command(parts[0], append(parts[1:], f.Name())...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		return "", err
	}
	b, err := os.ReadFile(f.Name())
	return string(b), err
}

func roleDesignCmd() *cobra.Command {
	var mods []string
	var backend, modelName string
	var allowFiles, createAll, showCtx, readOnly, noReadOnly, acceptWarn bool
	c := &cobra.Command{
		Use:   "design PROMPT...",
		Short: "Ask an AI to design least-privilege roles from a plain-words request",
		Long: `Describe the access ("read-only access to EKS in account 1234, cluster prod")
and an AI proposes role specs, possibly several across modules (EKS needs an AWS
role and a Kubernetes role). Every permission is checked against the module
catalogues: ids that do not exist are flagged and dropped, write actions are
refused for a read-only request, wildcards and sensitive actions are flagged, and
the module validates the spec as role create does. You see each role with the
reason for each permission, then choose create, edit ($EDITOR) or cancel.
Nothing is created without that choice, and no cloud changes until you bind.

What is sent: your request, each module's role-spec keys, its config with secrets
removed, existing role names and catalogue matches (--show-context prints it).
Backends are the same as agentctl assist (--backend auto tries claude, then
anthropic, openrouter, openai; codex only when named and confirmed).`,
		Example: `  agentctl role design "read-only access to EKS in account 1234, cluster prod"
  agentctl role design --module gcp "let the bot read BigQuery tables in project p1"
  agentctl role design --yes-to-create "read-only view of the GitHub repo acme/web"`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			interactive := assistTTY()
			in := bufio.NewReader(cmd.InOrStdin())
			w, ew := cmd.OutOrStdout(), cmd.ErrOrStderr()
			ok := false
			if backend == app.BackendCodex {
				if interactive {
					fmt.Fprintf(ew, "WARNING: %s\nUse codex anyway? [y/N] ", app.AssistCodexWarning)
					if !yes(readLine(in)) {
						return errors.New("codex not confirmed")
					}
					ok = true
				} else {
					ok = allowFiles
				}
			}
			be, err := designBackendFn(app.AssistBackendOpts{Name: backend, Model: modelName, FileAccessOK: ok}, st)
			if err != nil {
				return err
			}
			if readOnly && noReadOnly {
				return errors.New("--read-only and --no-read-only exclude each other")
			}
			req := app.DesignRequest{Prompt: strings.Join(args, " "), Modules: mods, ReadOnly: readOnly, ReadOnlyExplicit: readOnly || noReadOnly}
			d, err := a.PrepareDesign(cmd.Context(), req)
			if err != nil {
				return err
			}
			system, user := d.Preview()
			if d.ReadOnly {
				fmt.Fprintln(ew, "Read-only: yes. Write, admin and credential permissions are refused. (--no-read-only turns this off)")
			} else {
				fmt.Fprintln(ew, "Read-only: no. Write permissions are allowed, with warnings. (--read-only turns this on)")
			}
			fmt.Fprintf(ew, "Backend: %s. It only proposes; nothing is created without your choice.\n", be.Name())
			if showCtx {
				fmt.Fprintf(ew, "\n--- system prompt ---\n%s\n\n--- message ---\n%s\n--- end ---\n\n", system, user)
			} else {
				fmt.Fprintf(ew, "The request sends %d bytes: rules, module schemas, redacted config, role names and your words (no secrets). --show-context prints it.\n", len(system)+len(user))
			}
			if !g.yes {
				if !interactive {
					return errors.New("confirmation needed: re-run with --yes to send the request")
				}
				fmt.Fprint(ew, "Send it? [y/N] ")
				if !yes(readLine(in)) {
					return errors.New("not sent")
				}
			}
			if err := d.Ask(cmd.Context(), be); err != nil {
				return err
			}
			return designLoop(cmd.Context(), d, in, w, ew, interactive, createAll, acceptWarn)
		},
	}
	c.Flags().StringSliceVar(&mods, "module", nil, "design only for these modules (repeatable)")
	c.Flags().StringVar(&backend, "backend", "auto", "auto, claude, codex, anthropic, openai or openrouter")
	c.Flags().StringVar(&modelName, "model", "", "model name (openai and openrouter need one)")
	c.Flags().BoolVar(&allowFiles, "allow-file-access", false, "without a terminal: accept that --backend codex can read your files")
	c.Flags().BoolVar(&showCtx, "show-context", false, "print everything that is sent before sending it")
	c.Flags().BoolVar(&createAll, "yes-to-create", false, "create every proposed role that passed the checks, without asking (the only way to create without a terminal); refuses roles with warnings unless --accept-warnings")
	c.Flags().BoolVar(&acceptWarn, "accept-warnings", false, "with --yes-to-create: also create roles that have warnings (wildcards, data reads, Resource *)")
	c.Flags().BoolVar(&readOnly, "read-only", false, "refuse write, admin and credential permissions (default: on when your words say read-only)")
	c.Flags().BoolVar(&noReadOnly, "no-read-only", false, "allow write permissions, with warnings, even if your words say read-only")
	return c
}

func printDesign(w io.Writer, d *app.Design) {
	if d.Notes != "" {
		fmt.Fprintf(w, "%s\n\n", d.Notes)
	}
	d.With(func(roles []*app.DesignRole) { printRoles(w, roles) })
}

func printRoles(w io.Writer, roles []*app.DesignRole) {
	for i, r := range roles {
		fmt.Fprintf(w, "[%d] %s  (module %s)\n", i+1, r.Name, r.Module)
		if r.Description != "" {
			fmt.Fprintf(w, "    %s\n", r.Description)
		}
		for _, p := range r.Permissions {
			fmt.Fprintf(w, "    - %s", p.ID)
			if p.Why != "" {
				fmt.Fprintf(w, ": %s", p.Why)
			}
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "    spec:\n%s", indentBlock(r.SpecYAML(), "      "))
		if r.Notes != "" {
			fmt.Fprintf(w, "    note: %s\n", r.Notes)
		}
		for _, x := range r.Dropped {
			fmt.Fprintf(w, "    DROPPED %s: %s\n", x.ID, x.Reason)
		}
		for _, x := range r.Warnings {
			fmt.Fprintf(w, "    WARNING %s\n", x)
		}
		for _, x := range r.Errors {
			fmt.Fprintf(w, "    ERROR %s\n", x)
		}
		fmt.Fprintln(w)
	}
}

func indentBlock(s, p string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString(p + l + "\n")
	}
	return b.String()
}

func designLoop(ctx context.Context, d *app.Design, in *bufio.Reader, w, ew io.Writer, interactive, createAll, acceptWarn bool) error {
	printDesign(w, d)
	if !interactive || createAll {
		if !createAll {
			fmt.Fprintln(ew, "No terminal: nothing was created. Re-run with --yes-to-create to create the roles that passed the checks.")
			return nil
		}
		return designCreate(d, w, ew, acceptWarn)
	}
	for i := range d.Roles {
		for {
			r := d.Roles[i]
			if r.Created {
				break
			}
			fmt.Fprintf(ew, "[%d] %s: (c)reate, (e)dit, (s)kip, (q)uit? ", i+1, r.Name)
			switch strings.ToLower(readLine(in)) {
			case "c", "create":
				err := d.Create(i, false)
				if errors.Is(err, app.ErrNeedsAccept) {
					fmt.Fprintf(ew, "%s has %d warning(s) (shown above). Type yes to create it anyway: ", r.Name, len(r.Warnings))
					if !yes(readLine(in)) {
						continue
					}
					err = d.Create(i, true)
				}
				if err != nil {
					fmt.Fprintln(ew, "not created:", err)
					continue
				}
				fmt.Fprintf(w, "created role %s (bind it with: agentctl bind AGENT %s)\n", r.Name, r.Name)
			case "e", "edit":
				out, err := designEditFn(r.SpecYAML())
				if err != nil {
					fmt.Fprintln(ew, "edit:", err)
					continue
				}
				name, desc, spec, err := app.ParseSpecYAML(out)
				if err != nil {
					fmt.Fprintln(ew, "edit:", err)
					continue
				}
				_ = d.SetSpec(i, name, desc, spec)
				d.With(func(roles []*app.DesignRole) { printRoles(w, roles[i:i+1]) })
				continue
			case "s", "skip":
			case "q", "quit", "":
				return nil
			default:
				continue
			}
			break
		}
	}
	return nil
}

func designCreate(d *app.Design, w, ew io.Writer, accept bool) error {
	var failed int
	n := 0
	d.With(func(roles []*app.DesignRole) { n = len(roles) })
	for i := 0; i < n; i++ {
		var name string
		d.With(func(roles []*app.DesignRole) { name = roles[i].Name })
		err := d.Create(i, accept)
		if errors.Is(err, app.ErrNeedsAccept) {
			err = fmt.Errorf("%w: re-run with --accept-warnings if you accept them", err)
		}
		if err != nil {
			fmt.Fprintf(ew, "not created: %s: %v\n", name, err)
			failed++
			continue
		}
		fmt.Fprintf(w, "created role %s\n", name)
	}
	if failed > 0 {
		return fmt.Errorf("%d role(s) not created", failed)
	}
	return nil
}
