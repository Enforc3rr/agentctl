package agentrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Enforc3rr/agentctl/internal/agentcmd"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

const (
	// maxSteps bounds the model calls in one turn.
	maxSteps = 40
	// maxHistory is the serialized size history.json is trimmed to.
	maxHistory  = 200 << 10
	historyFile = "history.json"
)

// byokDriver is the built-in agent loop: it calls the provider's API with the
// stored key and runs the model's tool calls itself.
type byokDriver struct {
	cfg    Config
	prov   provider
	tools  *toolbox
	key    string
	system string

	mu   sync.Mutex
	hist []msg
	load bool
	// fresh is set during a fresh run: history is neither read nor saved.
	fresh bool
}

func init() { factories[model.KindBYOK] = newBYOK }

// checkBYOK validates what a byok agent needs besides the key.
func checkBYOK(spec model.ManagedSpec) error {
	if !model.ValidProvider(spec.Provider) {
		return fmt.Errorf("byok agent has no valid provider (%s)", strings.Join(model.Providers, ", "))
	}
	if spec.Model == "" && spec.Provider != model.ProviderAnthropic {
		return fmt.Errorf("%s agents need --model (there is no default)", spec.Provider)
	}
	return module.CheckEndpoint("base URL", spec.BaseURL)
}

func newBYOK(c Config) (Driver, error) {
	if err := checkBYOK(c.Spec); err != nil {
		return nil, err
	}
	if c.APIKey == "" {
		return nil, errors.New("no API key: AGENTCTL_LLM_API_KEY is not set (run `agentctl provider set " + c.Spec.Provider + "`, then start the agent)")
	}
	h := newHTTPAPI(c.APIKey)
	prov, err := newProvider(c.Spec, c.APIKey, h)
	if err != nil {
		return nil, err
	}
	// The commands the agent runs never see the key, even if some variable
	// happens to hold it.
	var env []string
	for _, kv := range c.Env {
		if _, v, ok := strings.Cut(kv, "="); ok && v == c.APIKey {
			continue
		}
		env = append(env, kv)
	}
	logf := func(f string, a ...any) {
		c.logf("%s", strings.ReplaceAll(fmt.Sprintf(f, a...), c.APIKey, "[redacted]"))
	}
	tb, err := newToolbox(c.Workdir, env, c.Spec.Access, logf)
	if err != nil {
		return nil, err
	}
	if c.Rules != nil && len(c.Rules.Sets) > 0 && c.Spec.Access != model.AccessFull {
		tb.cmd = &agentcmd.Runner{Rules: c.Rules}
	}
	d := &byokDriver{cfg: c, prov: prov, tools: tb, key: c.APIKey}
	d.system = d.systemPrompt()
	return d, nil
}

func (d *byokDriver) systemPrompt() string {
	var names []string
	for _, t := range d.tools.defs() {
		names = append(names, t.Name)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s, an agent run by agentctl. Your working folder is %s; your file tools cannot reach anything outside it.\n", d.cfg.Name, d.tools.root)
	fmt.Fprintf(&b, "Access level: %s. Tools available: %s.\n", d.cfg.Spec.Access, strings.Join(names, ", "))
	switch d.cfg.Spec.Access {
	case model.AccessRead:
		b.WriteString("You can only read; you cannot change files" + d.commandText() + ".\n")
	case model.AccessEdit:
		b.WriteString("You can read and change files in the working folder" + d.commandText() + ".\n")
	case model.AccessFull:
		b.WriteString("run_command runs in the working folder with this agent's cloud credentials in its environment, so commands you run act with the permissions granted to this agent.\n")
	}
	b.WriteString("Answer concisely: your reply is shown in a chat.")
	return b.String()
}

// commandText finishes "you cannot ..." in the system prompt: with command
// sets, run_command runs only the allowed commands.
func (d *byokDriver) commandText() string {
	if d.tools.cmd != nil {
		return "; run_command takes a program and its arguments as a list and runs only the allowed commands, with no shell"
	}
	return "; you cannot run commands"
}

func (d *byokDriver) redact(s string) string {
	if d.key != "" {
		s = strings.ReplaceAll(s, d.key, "[redacted]")
	}
	return s
}

// Turn runs the prompt, then model calls and tools until the model is done.
func (d *byokDriver) Turn(ctx context.Context, prompt string) (string, error) {
	return d.TurnStream(ctx, prompt, nil)
}

// TurnStream is Turn that sends the model's text to st as it arrives (the
// request then asks the provider to stream). Tool calls are put together
// and run as usual; only text streams. st nil: no streaming.
func (d *byokDriver) TurnStream(ctx context.Context, prompt string, st *Streamer) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if isFresh(ctx) {
		// A fresh run starts from an empty conversation and leaves the chat
		// history (in memory and in history.json) as it was.
		saved, savedLoad := d.hist, d.load
		d.hist, d.load, d.fresh = nil, true, true
		defer func() { d.hist, d.load, d.fresh = saved, savedLoad, false }()
	}
	if !d.load {
		d.hist, d.load = d.readHistory(), true
	}
	before := append([]msg(nil), d.hist...)
	d.hist = append(d.hist, msg{Role: "user", Text: prompt})
	var out *textOut
	if st != nil {
		out = newTextOut(d.key, st)
	}
	reply, err := d.loop(ctx, out)
	if err != nil {
		// Forget the failed turn so history stays a valid conversation.
		d.hist = before
		d.saveHistory()
		return "", errors.New(d.redact(err.Error()))
	}
	return d.redact(reply), nil
}

func (d *byokDriver) loop(ctx context.Context, out *textOut) (string, error) {
	tools := d.tools.defs()
	rec := transcript.FromContext(ctx)
	var last string
	retriedContext := false
	for step := 1; ; step++ {
		ans, err := d.prov.chat(ctx, d.system, d.hist, tools, out)
		if err != nil {
			if isContextLength(err) {
				if !retriedContext && d.trimHalf() {
					retriedContext = true
					d.cfg.logf("the conversation is too long for the model: dropped the oldest half of the turns, trying again")
					step--
					continue
				}
				return "", fmt.Errorf("%w; the conversation is too long for the model: stop the agent and delete %s to start a new one", err, d.historyPath())
			}
			return "", err
		}
		ans.Text = d.redact(ans.Text) // nothing the model echoes may put the key into history or chat
		d.uniqueIDs(&ans)
		for i := range ans.Calls {
			ans.Calls[i].Args = d.redact(ans.Calls[i].Args)
		}
		if strings.TrimSpace(ans.Text) != "" {
			rec.Text(ans.Text)
		}
		for _, c := range ans.Calls {
			rec.Tool(c.ID, c.Name, rec.RedactJSON(c.Args))
		}
		switch {
		case ans.Refused != nil:
			text := "(the model refused to answer)"
			if r := d.redact(*ans.Refused); r != "" {
				text = "(the model refused: " + r + ")"
			}
			return d.finish(text), nil
		case ans.Filtered:
			return d.finish("(blocked by the provider's content filter)"), nil
		}
		am := msg{Role: "assistant", Text: ans.Text, Calls: ans.Calls}
		if strings.TrimSpace(am.Text) == "" {
			am.Text = ""
			if len(am.Calls) == 0 {
				am.Text = "(empty response)"
			}
		}
		d.hist = append(d.hist, am)
		if strings.TrimSpace(ans.Text) != "" {
			last = ans.Text
		}
		if len(ans.Calls) == 0 {
			if ans.Cut {
				last += "\n[cut: the model reached its output limit]"
			}
			d.saveHistory()
			return last, nil
		}
		res := msg{Role: "user"}
		for _, c := range ans.Calls {
			switch {
			case step >= maxSteps:
				res.Results = append(res.Results, toolResult{CallID: c.ID, Content: "not run: the step limit for one turn was reached", IsError: true})
				continue
			case ans.Cut:
				res.Results = append(res.Results, toolResult{CallID: c.ID, Content: "not run: your answer was cut off by the output limit, so this tool call is incomplete; send a shorter call (write big files in smaller pieces)", IsError: true})
				continue
			}
			out, err := d.tools.call(ctx, c.Name, c.Args)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			r := toolResult{CallID: c.ID, Content: d.redact(capTo(out, toolResultMax))}
			if err != nil {
				r.Content, r.IsError = d.redact(capTo(err.Error(), toolResultMax)), true
			}
			res.Results = append(res.Results, r)
			rec.Result(c.ID, r.Content, r.IsError)
		}
		d.hist = append(d.hist, res)
		if step >= maxSteps {
			d.cfg.logf("turn stopped at the step limit (%d)", maxSteps)
			note := fmt.Sprintf("[stopped after %d steps without finishing; send another message to continue]", maxSteps)
			if last != "" {
				note = last + "\n" + note
			}
			return d.finish(note), nil
		}
		d.saveHistory()
	}
}

// toolResultMax leaves room for the exit status or timeout line a command's
// output ends with: the body is cut first (at maxToolOutput), the suffix stays.
const toolResultMax = maxToolOutput + 1024

func capTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return Truncate(s, n)
}

// finish ends a turn early: the reply is recorded as the assistant's last
// message, so the history alternates properly and the next prompt is not a
// second user message after tool results.
func (d *byokDriver) finish(text string) string {
	d.hist = append(d.hist, msg{Role: "assistant", Text: text})
	d.saveHistory()
	return text
}

// uniqueIDs gives empty or repeated tool call IDs a synthetic unique one.
func (d *byokDriver) uniqueIDs(a *answer) {
	seen := map[string]bool{}
	for i := range a.Calls {
		id := a.Calls[i].ID
		if id == "" || seen[id] {
			id = fmt.Sprintf("agentctl_%d_%d", len(d.hist), i)
		}
		seen[id] = true
		a.Calls[i].ID = id
	}
}

// trimHalf drops the oldest half of the earlier turns (never the current one,
// never part of a turn). It reports whether anything was dropped.
func (d *byokDriver) trimHalf() bool {
	var starts []int
	for i, m := range d.hist {
		if m.isTurnStart() {
			starts = append(starts, i)
		}
	}
	earlier := len(starts) - 1
	if earlier < 1 {
		return false
	}
	d.hist = d.hist[starts[(earlier+1)/2]:]
	return true
}

func (d *byokDriver) historyPath() string { return filepath.Join(d.cfg.Dir, historyFile) }

func (d *byokDriver) readHistory() []msg {
	b, err := os.ReadFile(d.historyPath())
	if err != nil {
		return nil
	}
	var h []msg
	if json.Unmarshal(b, &h) != nil {
		d.cfg.logf("%s is unreadable: starting a new conversation", historyFile)
		return nil
	}
	return validHistory(h)
}

// validHistory drops a damaged start or end (a tool call without its result),
// so a provider never gets a conversation it would reject.
func validHistory(h []msg) []msg {
	// An empty text block is rejected by some providers; heal an old history.
	for i := range h {
		if strings.TrimSpace(h[i].Text) != "" {
			continue
		}
		switch {
		case h[i].Role == "assistant" && len(h[i].Calls) == 0:
			h[i].Text = "(empty response)"
		case h[i].Role == "user" && len(h[i].Results) == 0:
			h[i].Text = "(empty message)"
		default:
			h[i].Text = ""
		}
	}
	for len(h) > 0 && !h[0].isTurnStart() {
		h = h[1:]
	}
	for i, m := range h {
		if m.Role == "assistant" && len(m.Calls) > 0 {
			if i+1 >= len(h) || len(h[i+1].Results) != len(m.Calls) {
				return h[:turnStartBefore(h, i)]
			}
		}
	}
	return h
}

// turnStartBefore is the index of the turn start at or before i.
func turnStartBefore(h []msg, i int) int {
	for ; i > 0 && !h[i].isTurnStart(); i-- {
	}
	return i
}

// trimHistory drops the oldest whole turns until the serialized history is
// under limit. The last turn always stays, and a turn is never split, so a
// tool call is never separated from its result.
func trimHistory(h []msg, limit int) []msg {
	for {
		b, _ := json.Marshal(h)
		if len(b) <= limit {
			return h
		}
		next := -1
		for i := 1; i < len(h); i++ {
			if h[i].isTurnStart() {
				next = i
				break
			}
		}
		if next < 0 {
			return h // only the current turn is left
		}
		h = h[next:]
	}
}

func (d *byokDriver) saveHistory() {
	if d.fresh {
		return
	}
	d.hist = trimHistory(d.hist, maxHistory)
	b, err := json.Marshal(d.hist)
	if err == nil {
		err = writeFileAtomic(d.historyPath(), b)
	}
	if err != nil {
		d.cfg.logf("cannot save %s: %v", historyFile, err)
	}
}
