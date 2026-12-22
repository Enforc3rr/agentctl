package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// plannerLoop drives a deploy request: the planner's questions as prompts, the
// plan printed, one confirm, then Execute. Without a terminal it prints what
// it has and stops: questions cannot be answered and nothing is created.
func plannerLoop(ctx context.Context, pl app.Planner, turn *app.PlanTurn, in *bufio.Reader, w, ew io.Writer, interactive, acceptWarn bool) error {
	for {
		if turn.Message != "" {
			fmt.Fprintf(w, "\n%s\n", turn.Message)
		}
		switch {
		case turn.Question != nil && turn.Question.ID == "assist.delegate" && g.yes:
			fmt.Fprintf(ew, "%s\n--yes: sending it.\n", turn.Question.Prompt)
			var err error
			if turn, err = pl.Answer(ctx, turn.Question.ID, "yes"); err != nil {
				return err
			}
			if turn.Delegate != nil {
				return assistLoop(ctx, turn.Session, turn.Delegate, in, w, ew, interactive)
			}
		case turn.Question != nil:
			if !interactive {
				printQuestion(w, turn.Question)
				fmt.Fprintln(ew, "No terminal: the assistant has more questions. Run `agentctl assist` in a terminal to answer them. Nothing was created.")
				return nil
			}
			ans, ok, err := askQuestion(in, ew, turn.Question)
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("stopped: nothing was created")
			}
			fmt.Fprintln(ew, "Thinking...")
			if turn, err = pl.Answer(ctx, turn.Question.ID, ans); err != nil {
				return err
			}
			if turn.Delegate != nil {
				return assistLoop(ctx, turn.Session, turn.Delegate, in, w, ew, interactive)
			}
		case turn.Plan != nil:
			printPlan(w, turn.Plan)
			if len(turn.Plan.Errors) > 0 {
				return errors.New("the plan has problems (listed above): nothing was created")
			}
			if !interactive {
				fmt.Fprintln(ew, "No terminal: nothing was created. Run `agentctl assist` in a terminal to confirm, or use the commands above.")
				return nil
			}
			if len(turn.Plan.Warnings) > 0 {
				// --yes never accepts warnings: only --accept-warnings or a typed yes
				if !acceptWarn {
					fmt.Fprint(ew, "\nAccept these warnings? [y/N] ")
					if !yes(readLine(in)) {
						return errors.New("warnings not accepted: nothing was created")
					}
				}
				if _, err := pl.Edit("accept_warnings", "true"); err != nil {
					return err
				}
			}
			if !g.yes {
				fmt.Fprint(ew, "\nCreate all of this? [y/N] ")
				if !yes(readLine(in)) {
					return errors.New("not confirmed: nothing was created")
				}
			}
			prog := func(pp app.PlanProgress) {
				if pp.State == app.StepRunning && pp.Total == 0 {
					fmt.Fprintf(ew, "  %s...\n", pp.Step)
				}
				if pp.State == app.StepRunning && pp.Total > 0 {
					fmt.Fprintf(ew, "  %s: %s (%d of %d)\n", pp.Step, pp.Label, pp.Done, pp.Total)
				}
			}
			res, err := pl.Execute(ctx, prog)
			if err == nil && res.Issue != nil && res.Issue.Confirm != "" {
				// opening a port to the network is never done without a yes
				fmt.Fprintf(ew, "\n%s\nOpen it? [y/N] ", res.Issue.Confirm)
				if yes(readLine(in)) {
					if _, err := pl.Edit("accept_listener", "true"); err != nil {
						return err
					}
					res, err = pl.Execute(ctx, prog)
				}
			}
			if err != nil {
				return err
			}
			if res.Issue != nil && res.Issue.Docker != nil {
				f := res.Issue.Docker.Fix
				fmt.Fprintf(ew, "\n%s %s\n", f.Problem, f.Note)
				if f.Display() != "" {
					fmt.Fprintf(ew, "Run: %s\nThen run this command again. %s\n", f.Display(), res.Left())
				}
			}
			if res.Issue != nil && res.Issue.Restart != "" {
				fmt.Fprintf(ew, "\n%s\n%s\n", res.Issue.Restart, res.Left())
			}
			if res.Failed != "" {
				fmt.Fprintf(w, "\nStopped at: %s\nCreated so far: %s\n", res.Failed, strings.Join(res.Created, "; "))
				return fmt.Errorf("%s failed: %w", res.Failed, res.Err)
			}
			fmt.Fprintf(w, "\nDone. Created: %s.\n", strings.Join(res.Created, "; "))
			if !turn.Plan.Agent.Start {
				fmt.Fprintf(w, "The agent is stopped. Start it with `agentctl agent start %s`.\n", res.Agent)
			}
			return nil
		default:
			if turn.Message != "" {
				return errors.New("no plan was made")
			}
			return nil
		}
	}
}

func printQuestion(w io.Writer, q *app.PlanQuestion) {
	head := q.Prompt
	if q.Steps > 0 {
		head = fmt.Sprintf("[%s %d/%d] %s", q.Module, q.Step, q.Steps, q.Prompt)
	}
	fmt.Fprintf(w, "\n%s\n", head)
	if q.Hint != "" {
		fmt.Fprintf(w, "  %s\n", q.Hint)
	}
	for i, o := range q.Options {
		h := ""
		if o.Hint != "" {
			h = "  (" + o.Hint + ")"
		}
		mark := " "
		if o.Value == q.Default {
			mark = "*"
		}
		fmt.Fprintf(w, " %s%d) %s%s\n", mark, i+1, o.Label, h)
		if o.Warning != "" {
			fmt.Fprintf(w, "      warning: %s\n", o.Warning)
		}
	}
}

// askQuestion prints a question and reads the answer: a number, an option
// name, or free text where the question allows it. Empty takes the default.
// A hidden prompt is not needed: the planner never asks for secrets.
func askQuestion(in *bufio.Reader, ew io.Writer, q *app.PlanQuestion) (string, bool, error) {
	printQuestion(ew, q)
	if q.Kind == "text" || q.AllowOther {
		fmt.Fprint(ew, "  type a number, a value, or q to stop > ")
	} else {
		fmt.Fprint(ew, "  type a number, or q to stop > ")
	}
	line, err := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		return "", false, nil
	}
	if line == "q" && q.Kind != "text" {
		return "", false, nil
	}
	if line == "" {
		line = q.Default
	}
	if len(q.Options) == 2 && q.Options[0].Value == "no" && q.Options[1].Value == "yes" {
		switch strings.ToLower(line) { // y and n are enough for a yes or no question
		case "y":
			line = "yes"
		case "n":
			line = "no"
		}
	}
	return line, true, nil
}

func printPlan(w io.Writer, p *app.Plan) {
	fmt.Fprintf(w, "\nPlan (nothing exists yet)\n  agent    %s  (%s, %s", p.Agent.Name, p.Agent.Kind, p.Agent.Runtime)
	if p.Agent.Model != "" {
		fmt.Fprintf(w, ", model %s", p.Agent.Model)
	}
	start := "stopped"
	if p.Agent.Start {
		start = "started"
	}
	fmt.Fprintf(w, ")  %s after it is created\n  task\n%s\n", start, indentWrap(p.Agent.Instructions, 76, "    "))
	for _, r := range p.NewRoles {
		fmt.Fprintf(w, "  new role %s  (%s)  %s\n", r.Name, r.Module, r.Summary)
	}
	if len(p.Grants) > 0 {
		fmt.Fprintf(w, "  access   %s\n", strings.Join(p.Grants, ", "))
	}
	fmt.Fprintln(w, "Steps")
	for i, s := range p.Steps {
		fmt.Fprintf(w, "  %d. %s\n", i+1, s)
	}
	for _, x := range p.Warnings {
		fmt.Fprintf(w, "warning: %s\n", x)
	}
	for _, x := range p.Errors {
		fmt.Fprintf(w, "ERROR: %s\n", x)
	}
	if p.CLI != "" {
		fmt.Fprintf(w, "Same thing by hand\n  %s\n", strings.ReplaceAll(p.CLI, "\n", "\n  "))
	}
}

// indentWrap shows text in full, wrapped at width, with control and invisible
// characters escaped so the screen cannot lie about what the agent gets.
func indentWrap(s string, width int, indent string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = app.Printable(strings.TrimRight(line, "\r"))
		cur := ""
		for _, word := range strings.Fields(line) {
			for len(word) > width { // a word longer than the line
				if cur != "" {
					out = append(out, indent+cur)
					cur = ""
				}
				cut := width
				for cut > 0 && !utf8.RuneStart(word[cut]) {
					cut--
				}
				out = append(out, indent+word[:cut])
				word = word[cut:]
			}
			switch {
			case cur == "":
				cur = word
			case len(cur)+1+len(word) <= width:
				cur += " " + word
			default:
				out = append(out, indent+cur)
				cur = word
			}
		}
		out = append(out, indent+cur)
	}
	return strings.Join(out, "\n")
}
