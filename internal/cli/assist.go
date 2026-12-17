package cli

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/term"

	"github.com/Enforc3rr/agentctl/internal/app"
)

func init() {
	app.AssistRunner = runInProcess
	app.AssistCobraParse = cobraParse
	app.AssistDoctor = func(ctx context.Context) string {
		var b bytes.Buffer
		printDoctorPlain(&b, app.RunDoctor(ctx, Version))
		return b.String()
	}
}

// printDoctorPlain is printDoctor without colour.
func printDoctorPlain(w io.Writer, res []app.CheckResult) {
	for _, r := range res {
		fmt.Fprintf(w, "%-5s %-18s %s\n", r.Status, r.Check, r.Message)
		if r.Hint != "" {
			fmt.Fprintf(w, "%-5s %-18s fix: %s\n", "", "", r.Hint)
		}
	}
}

// runInProcess runs a command line through a fresh command tree in this
// process. No shell is involved: argv is handed to cobra as it is. The
// assistant's allowlist has already been applied by the caller.
func runInProcess(ctx context.Context, argv []string) (string, error) {
	root := NewRoot()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(argv)
	err := root.ExecuteContext(ctx)
	g = globals{}
	return out.String(), err
}

// cobraParse parses an argv with a fresh copy of the real command's flag set,
// so the allowlist can check that agentctl reads the line the way it did.
func cobraParse(argv []string) (flags, pos []string, err error) {
	root := NewRoot()
	cmd, rest, err := root.Find(argv)
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.ParseFlags(rest); err != nil {
		return nil, nil, err
	}
	pos = cmd.Flags().Args()
	if cmd.Args != nil {
		if err := cmd.Args(cmd, pos); err != nil {
			return nil, nil, err
		}
	}
	cmd.Flags().Visit(func(f *pflag.Flag) { flags = append(flags, f.Name) })
	return flags, pos, nil
}

// assistTTY says whether the assistant may ask the user questions. Tests set it.
var assistTTY = isTTY

func assistCmd() *cobra.Command {
	var backend, modelName string
	var allowFiles bool
	var showCtx, acceptWarn bool
	c := &cobra.Command{
		Use:   "assist [PROMPT...]",
		Short: "Ask Claude Code, Codex or a model of your own to deploy an agent or set agentctl up",
		Long: `Describe what you want. For a new agent ("deploy an agent with AWS access that
reads all the resources") the assistant asks you the few things it needs (each
module has its own questions), finds a matching role or offers to create one,
and shows a plan. Nothing is created until you confirm the plan (--yes skips
that confirm; without a terminal it prints the plan and stops). Any other
request ("give bot the s3 role", "set up AWS") is handed to an assistant that
proposes agentctl commands (a second request, with the workspace view and the
command reference).

That assistant can only propose: every command is
checked against a fixed allowlist in agentctl, then shown to you, and runs only
if you approve it (a, approve; s, skip; e, edit; q, stop). Destructive or
granting steps ask a second time. Nothing runs through a shell.

Secrets never go to the model and are never taken from it. What is sent is a
redacted view of the workspace (agentctl.yaml with secrets removed, agent and
role names, the doctor report, whether each provider key is set) and the
command reference; you see a summary and are asked before the first request
(--show-context prints all of it). When a step needs an API key or token, you
type it at a hidden prompt.

Backends: --backend auto (default) uses the claude CLI, then the codex CLI,
then a stored provider key (anthropic, openai, openrouter); name one to force it.
Codex is never chosen automatically: --backend codex shows a warning (its sandbox can read your files) and needs a yes every session, or --allow-file-access without a terminal.
Without a terminal the assistant only prints its proposals (needs --yes to send)
and runs nothing. At most 20 steps per session.`,
		Example: `  agentctl assist "set up AWS for my deploy bot with S3 read access"
  agentctl assist --backend anthropic --show-context "create a read-only GitHub role"
  agentctl assist --yes "what is missing in my setup?" < /dev/null   # proposals only`,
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
			ok := false
			if backend == app.BackendCodex {
				if interactive {
					// an explicit yes every session, whatever the flag says
					fmt.Fprintf(cmd.ErrOrStderr(), "WARNING: %s\nUse codex anyway? [y/N] ", app.AssistCodexWarning)
					if !yes(readLine(in)) {
						return errors.New("codex not confirmed")
					}
					ok = true
				} else {
					ok = allowFiles
				}
			}
			be, err := app.NewAssistBackend(app.AssistBackendOpts{Name: backend, Model: modelName, FileAccessOK: ok}, st)
			if err != nil {
				return err
			}
			w, ew := cmd.OutOrStdout(), cmd.ErrOrStderr()
			request := strings.TrimSpace(strings.Join(args, " "))
			if request == "" {
				if !interactive {
					return errors.New("say what you want help with: agentctl assist \"PROMPT\"")
				}
				fmt.Fprint(ew, "What do you want to set up? ")
				request, _ = in.ReadString('\n')
				request = strings.TrimSpace(request)
				if request == "" {
					return errors.New("nothing to do")
				}
			}
			pl, err := a.NewPlanner(be)
			if err != nil {
				return err
			}
			system, user := pl.Preview(cmd.Context())
			if pv, ok := pl.(interface {
				PreviewRequest(context.Context, string) (string, string)
			}); ok {
				system, user = pv.PreviewRequest(cmd.Context(), request)
			}
			fmt.Fprintf(ew, "Backend: %s. The assistant only proposes; nothing is created or run without your approval.\n", be.Name())
			if showCtx {
				fmt.Fprintf(ew, "\n--- system prompt ---\n%s\n\n--- message ---\n%s\n--- end ---\n\n", system, user)
			} else {
				fmt.Fprintf(ew, "First request sends %d bytes: the system rules, a redacted view of your workspace and your request (no secrets). --show-context prints it.\n", len(system)+len(user))
			}
			if !g.yes {
				if !interactive {
					return errors.New("confirmation needed: re-run with --yes to send the request (nothing will run without a terminal)")
				}
				fmt.Fprint(ew, "Send it? [y/N] ")
				if !yes(readLine(in)) {
					return errors.New("not sent")
				}
			}
			fmt.Fprintln(ew, "Thinking...")
			turn, err := pl.Ask(cmd.Context(), request)
			if err != nil {
				return err
			}
			return plannerLoop(cmd.Context(), pl, turn, in, w, ew, interactive, acceptWarn)
		},
	}
	c.Flags().StringVar(&backend, "backend", "auto", "auto, claude, codex, anthropic, openai or openrouter")
	c.Flags().StringVar(&modelName, "model", "", "model name (anthropic defaults to claude-opus-5-5; openai and openrouter need one)")
	c.Flags().BoolVar(&allowFiles, "allow-file-access", false, "without a terminal: accept that --backend codex can read your files (with a terminal you are asked every time)")
	c.Flags().BoolVar(&acceptWarn, "accept-warnings", false, "also create a plan that has warnings (wildcards, data reads, Resource *); --yes alone never accepts them")
	c.Flags().BoolVar(&showCtx, "show-context", false, "print everything that is sent before sending it")
	return c
}

func readLine(in *bufio.Reader) string {
	l, _ := in.ReadString('\n')
	return strings.TrimSpace(l)
}

func yes(s string) bool { s = strings.ToLower(s); return s == "y" || s == "yes" }

// assistLoop runs an assistant session. first is the turn already fetched (the
// planner hands one over), or nil to ask the model.
func assistLoop(ctx context.Context, s *app.AssistSession, first *app.AssistTurn, in *bufio.Reader, w, ew io.Writer, interactive bool) error {
	for {
		turn := first
		first = nil
		if turn == nil {
			var err error
			fmt.Fprintln(ew, "Thinking...")
			if turn, err = s.Next(ctx); err != nil {
				return err
			}
		}
		if turn.Message != "" {
			fmt.Fprintf(w, "\n%s\n", turn.Message)
		}
		if len(turn.Proposals) == 0 || turn.Done && !interactive {
			if !interactive {
				printProposals(w, turn)
			}
			return nil
		}
		if !interactive {
			printProposals(w, turn)
			fmt.Fprintln(ew, "No terminal: nothing was run.")
			return nil
		}
		for i, p := range turn.Proposals {
			stop, err := assistStep(ctx, s, p, i+1, len(turn.Proposals), in, w, ew)
			if err != nil {
				return err
			}
			if stop {
				s.Note("The user stopped the session.")
				fmt.Fprintln(ew, "Stopped.")
				return nil
			}
		}
		if turn.Done {
			return nil
		}
		if s.Approved() >= app.AssistMaxSteps {
			fmt.Fprintf(ew, "Reached the limit of %d steps.\n", app.AssistMaxSteps)
			return nil
		}
	}
}

func printProposals(w io.Writer, t *app.AssistTurn) {
	for i, p := range t.Proposals {
		switch {
		case p.Refused != "":
			fmt.Fprintf(w, "%d. REFUSED %s\n   %s\n", i+1, strings.Join(p.Argv, " "), p.Refused)
		case p.Secret != nil:
			fmt.Fprintf(w, "%d. needs secret: %s %s (you would be asked to type it)\n   why: %s\n", i+1, p.Secret.Kind, p.Secret.Name, p.Why)
		default:
			fmt.Fprintf(w, "%d. %s\n   why: %s\n", i+1, p.Step.Line(), p.Why)
		}
	}
}

// assistStep handles one proposal; stop says the user ended the session.
func assistStep(ctx context.Context, s *app.AssistSession, p app.AssistProposal, n, total int, in *bufio.Reader, w, ew io.Writer) (stop bool, err error) {
	fmt.Fprintf(ew, "\nStep %d of %d (%d/%d approved so far)\n", n, total, s.Approved(), app.AssistMaxSteps)
	if p.Refused != "" {
		fmt.Fprintf(ew, "REFUSED: %s\n  %s\n", strings.Join(p.Argv, " "), p.Refused)
		s.Note("REFUSED step " + strings.Join(p.Argv, " ") + ": " + p.Refused)
		return false, nil
	}
	if p.Secret != nil {
		return false, assistSecret(s, p, in, ew)
	}
	step := p.Step
	for {
		fmt.Fprintf(ew, "  %s\n  why: %s\n", step.Line(), p.Why)
		fmt.Fprint(ew, "  [a]pprove, [s]kip, [e]dit, [q] stop > ")
		switch strings.ToLower(readLine(in)) {
		case "a", "approve", "y":
			confirmed := false
			if step.Risky {
				text, high := s.Explain(step)
				if high {
					text = "HIGH RISK. " + text
				}
				fmt.Fprintf(ew, "  %s\n  Really run it? [y/N] ", strings.ReplaceAll(text, "\n", "\n  "))
				if !yes(readLine(in)) {
					fmt.Fprintln(ew, "  Not confirmed, skipped.")
					s.Note("USER SKIPPED (declined the confirmation) " + step.Line())
					return false, nil
				}
				confirmed = true
			}
			out, err := s.Execute(ctx, step, confirmed)
			if out != "" {
				fmt.Fprint(w, out)
				if !strings.HasSuffix(out, "\n") {
					fmt.Fprintln(w)
				}
			}
			if err != nil {
				fmt.Fprintf(ew, "  failed: %v\n", err)
			}
			return false, nil
		case "s", "skip", "n":
			s.Note("USER SKIPPED " + step.Line())
			return false, nil
		case "q", "quit", "stop":
			return true, nil
		case "e", "edit":
			fmt.Fprint(ew, "  command (without agentctl; quotes group words): ")
			argv, err := splitArgs(readLine(in))
			if err != nil {
				fmt.Fprintf(ew, "  %v\n", err)
				continue
			}
			ns, err := app.CheckAssistStep(argv, p.Why, nil)
			if err != nil {
				fmt.Fprintf(ew, "  refused: %v\n", err)
				continue
			}
			step = ns
		default:
			fmt.Fprintln(ew, "  type a, s, e or q")
		}
	}
}

func assistSecret(s *app.AssistSession, p app.AssistProposal, in *bufio.Reader, ew io.Writer) error {
	replace := false
	if p.Secret.Exists {
		fmt.Fprintf(ew, "\n  %s %s is ALREADY SET. Typing a value here will REPLACE the stored secret.\n  Replace it? [y/N] ", p.Secret.Kind, p.Secret.Name)
		if !yes(readLine(in)) {
			s.Note("USER KEPT the existing secret " + p.Secret.Kind + " " + p.Secret.Name)
			return nil
		}
		replace = true
	}
	fmt.Fprintf(ew, "  The assistant needs a secret: %s %s\n  why: %s\n  It is stored encrypted and is never sent to the model. Enter it hidden, or press enter to skip.\n  value: ", p.Secret.Kind, p.Secret.Name, p.Why)
	var val string
	if f := int(os.Stdin.Fd()); term.IsTerminal(f) {
		b, err := term.ReadPassword(f)
		fmt.Fprintln(ew)
		if err != nil {
			return err
		}
		val = string(b)
	} else {
		val = readLine(in)
	}
	val = strings.TrimSpace(val)
	if val == "" {
		s.Note("USER SKIPPED the secret " + p.Secret.Kind + " " + p.Secret.Name + " (it is not set)")
		return nil
	}
	if err := s.SetSecret(*p.Secret, val, replace); err != nil {
		fmt.Fprintf(ew, "  could not store it: %v\n", err)
		s.Note("storing the secret failed")
		return nil
	}
	fmt.Fprintln(ew, "  Stored.")
	return nil
}

// splitArgs splits a command line into arguments, honouring single and double
// quotes. It does no expansion of any kind: it only makes argv from text.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	in, quote := false, rune(0)
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}
