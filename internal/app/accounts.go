package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// Accounts of a module (plan 0049): the connections it has, plus what its own
// Discover found on this machine that is not connected yet. Everything that
// is about one provider (what to read, what to call it, what it needs) comes
// from the module; this file only joins, matches and stores.

// Account is one account the AI could use for a module.
type Account struct {
	Module string
	// Key identifies it in questions: "conn:NAME" (connected) or "found:ID".
	Key       string
	Conn      string // the connection name, when connected
	CandID    string // the candidate id, when found on this machine
	Name      string // the short name shown: a project, a profile
	Target    string
	Identity  string
	Source    string
	Connected bool
	Selected  bool // this machine's default (the star)
	Reachable bool // false for a connection that was not connected on this machine
	Ask       *module.CandidateAsk
	Base      map[string]any
	Warning   string // the module's caution about this account (it cannot create roles)
}

// Label is "Name" or "Name · Identity" for one line.
func (a Account) Label() string {
	if a.Name == "" {
		return a.Conn
	}
	return a.Name
}

// Accounts lists the accounts of a module: connected ones first, then the
// ones found on this machine. A module without connections has none.
func (a *App) Accounts(mod string) ([]Account, error) {
	if !a.HasConnections(mod) {
		return nil, nil
	}
	conns, err := a.Connections(mod)
	if err != nil {
		return nil, err
	}
	var out []Account
	for _, c := range conns {
		if c.Unconfirmed {
			continue // a default with no credentials in sight is not an account
		}
		target := strings.TrimSpace(strings.TrimPrefix(c.Label, c.Name))
		out = append(out, Account{Module: mod, Key: "conn:" + c.Name, Conn: c.Name, Name: Printable(c.Name), Target: Printable(target),
			Source: Printable(strings.TrimSuffix(c.Detail, module.NotConnectedHere)), Connected: true, Selected: c.Default,
			Reachable: !strings.Contains(c.Detail, module.NotConnectedHere)})
	}
	for _, f := range a.FoundAccounts(mod) {
		out = append(out, f)
	}
	return out, nil
}

// FoundAccounts lists what the module's Discover found on this machine that
// is not connected yet. A module that finds nothing, or fails, gives none.
func (a *App) FoundAccounts(mod string) []Account { return a.foundAccounts(mod, false) }

func (a *App) foundAccounts(mod string, fresh bool) []Account {
	if !a.HasConnections(mod) {
		return nil
	}
	step, err := a.connectStep(mod, fresh)
	if err != nil || step == nil {
		return nil
	}
	var out []Account
	for _, c := range step.Candidates {
		if c.Connected {
			continue
		}
		name := c.Name
		if name == "" {
			name = c.ID
		}
		out = append(out, Account{Module: mod, Key: "found:" + c.ID, CandID: c.ID, Name: Printable(name), Target: Printable(c.Target),
			Identity: Printable(c.Identity), Source: Printable(c.Source), Reachable: true, Ask: c.Ask, Base: c.Base, Warning: Printable(c.Warning)})
	}
	return out
}

// ConnectAccount connects a found account with the user's consent and
// returns the connection name. ask is the answer to the account's question.
func (a *App) ConnectAccount(acc Account, ask string) (string, []string, error) {
	if acc.Connected {
		return acc.Conn, nil, nil
	}
	name := a.freeConnName(acc.Module, acc.Name)
	var res *ConnectResult
	var err error
	if acc.Ask != nil {
		ask = strings.TrimSpace(ask)
		if ask == "" {
			return "", nil, errors.New(acc.Ask.Prompt)
		}
		manual := map[string]any{}
		for k, v := range acc.Base {
			manual[k] = v
		}
		manual[acc.Ask.Field] = ask
		manual["name"] = a.freeConnName(acc.Module, ask)
		res, err = a.Connect(acc.Module, nil, manual, []string{acc.CandID})
	} else {
		res, err = a.Connect(acc.Module, map[string]string{acc.CandID: name}, nil, []string{acc.CandID})
	}
	if err != nil {
		return "", nil, err
	}
	if len(res.Names) == 0 {
		return "", nil, errors.New("nothing was connected")
	}
	return res.Names[0], res.Checked, nil
}

var nonConnName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// freeConnName makes a valid connection name from want that no connection of
// the module has.
func (a *App) freeConnName(mod, want string) string {
	base := strings.Trim(nonConnName.ReplaceAllString(want, "-"), "-._")
	if base == "" || strings.EqualFold(base, "default") {
		base = mod
	}
	if len(base) > 55 {
		base = base[:55]
	}
	conns, _ := a.Connections(mod)
	taken := map[string]bool{}
	for _, c := range conns {
		taken[c.Name] = true
	}
	n := base
	for i := 2; taken[n]; i++ {
		n = fmt.Sprintf("%s-%d", base, i)
	}
	return n
}

// MatchAccount finds, in code, the accounts a text names: a whole word equal
// (ignoring case) to an account's Name or Target. Words under 3 characters
// never match.
func MatchAccount(text string, accts []Account) []Account {
	words := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z')
	}) {
		words[strings.Trim(w, ".-_")] = true
	}
	neg := negatedWords(text)
	var out []Account
	for _, ac := range accts {
		for _, n := range []string{ac.Name, ac.Target} {
			if n = strings.ToLower(strings.TrimSpace(n)); len(n) >= 3 && words[n] && !neg[n] {
				out = append(out, ac)
				break
			}
		}
	}
	return out
}

// NegatedAccounts are the accounts the text names after a negation ("not
// staging", "except prod", "anything but x"): never picked on their own.
func NegatedAccounts(text string, accts []Account) []Account {
	neg := negatedWords(text)
	var out []Account
	for _, ac := range accts {
		for _, n := range []string{ac.Name, ac.Target} {
			if n = strings.ToLower(strings.TrimSpace(n)); len(n) >= 3 && neg[n] {
				out = append(out, ac)
				break
			}
		}
	}
	return out
}

var negWords = map[string]bool{"not": true, "no": true, "never": true, "except": true, "but": true, "without": true, "avoid": true, "exclude": true, "excluding": true,
	"dont": true, "don't": true, "don\u2019t": true, "isnt": true, "other": true, "than": true, "instead": true, "skip": true}

// negatedWords: words within three words after a negation word.
func negatedWords(text string) map[string]bool {
	toks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r == '\'' || r == '\u2019' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z')
	})
	out := map[string]bool{}
	for i, t := range toks {
		if !negWords[strings.Trim(t, ".-_")] {
			continue
		}
		for j := i + 1; j < len(toks) && j <= i+3; j++ {
			out[strings.Trim(toks[j], ".-_")] = true
		}
	}
	return out
}

// notAName: what the model may call an account but is an agent kind, a model,
// a region or zone, or a tool.
var notAName = regexp.MustCompile(`^(claude|codex|gpt|gemini|llama|mistral|o[134])([-_.]|$)|^[a-z]{2,}-[a-z]+[0-9]+(-[a-z])?$|^(docker|gcloud|kubectl|aws|git|github|python|node)$`)

// unmatchedName says which name the request gives to an account that matches
// none. It is only the model's hint, and only when that word is literally in
// the request right after "project", "account", "profile" or "in": nothing
// is guessed from hyphens or digits.
func unmatchedName(text, hint string) string {
	hint = strings.ToLower(strings.Trim(strings.TrimSpace(hint), ".,;:'\"`"))
	if len(hint) < 3 || notAName.MatchString(hint) {
		return ""
	}
	toks := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z')
	})
	for i := 1; i < len(toks); i++ {
		if strings.Trim(toks[i], ".-_") != hint {
			continue
		}
		switch strings.Trim(toks[i-1], ".-_") {
		case "project", "account", "profile", "in":
			return hint
		}
	}
	return ""
}

// ---------- modules on and off, per machine ----------

// modulesFile is {workspace: {module: on}}, beside defaults.json.
type modulesFile map[string]map[string]bool

// ModulesPath is where the per-machine module switches are stored.
func ModulesPath() string { return filepath.Join(filepath.Dir(DefaultsPath()), "modules.json") }

// readModules reads the switches. A damaged file is never read as "nothing
// turned off": the last good copy is used, and when there is none, damaged is
// true and the caller falls back to "configured modules on, the rest off".
func readModules() (f modulesFile, damaged bool, err error) {
	b, err := os.ReadFile(ModulesPath())
	if errors.Is(err, os.ErrNotExist) {
		return modulesFile{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if json.Unmarshal(b, &f) == nil && f != nil {
		return f, false, nil
	}
	f = nil
	if g, gerr := os.ReadFile(ModulesPath() + ".good"); gerr == nil && json.Unmarshal(g, &f) == nil && f != nil {
		return f, true, nil // the last good copy; still reported as damaged
	}
	return nil, true, nil
}

// ModulesWarning is the one sentence to show when modules.json is damaged.
func (a *App) ModulesWarning() string {
	if _, damaged, _ := readModules(); damaged {
		return "Your module switches file (" + ModulesPath() + ") is damaged. Using the last good copy, or with none, only modules that are set up are on. Turn modules on or off in the module store (ctrl+g) to repair it."
	}
	return ""
}

// ModuleOff says whether the module is turned off on this machine: a stored
// "off", or (damaged file, no good copy) not set up. Existing roles and
// bindings are never touched by it.
func (a *App) ModuleOff(name string) bool { return !a.moduleOn(name, false) }

// RequireModuleOn is the error a path that would create something new returns
// for a module turned off.
func (a *App) RequireModuleOn(name string) error {
	if a.ModuleOff(name) {
		return fmt.Errorf("the %s module is turned off on this machine: turn it on in the module store (agentctl tui, then ctrl+g), then try again", name)
	}
	return nil
}

// ModuleEnabled says whether the AI may offer the module on this machine.
// Without a stored choice a module with settings is on, and so is one with
// an account found on the machine.
func (a *App) ModuleEnabled(name string) bool { return a.moduleOn(name, true) }

// moduleOn: full is false for the check that stops new things (only an
// explicit off, or the damaged-file fallback, says no).
func (a *App) moduleOn(name string, full bool) bool {
	f, damaged, err := readModules()
	if err == nil {
		if v, ok := f[a.workspaceKey()][name]; ok {
			return v
		}
		if damaged {
			return len(a.WS.ModuleConfig(name)) > 0
		}
	}
	if !full {
		return true
	}
	if m, err := a.Module(name); err == nil && len(m.Info().Config) == 0 {
		return true // nothing to set up
	}
	if len(a.WS.ModuleConfig(name)) > 0 {
		return true
	}
	return len(a.FoundAccounts(name)) > 0
}

// SetModuleEnabled turns a module on or off on this machine. An untrusted
// plugin cannot be turned on before it is trusted (TrustModule).
func (a *App) SetModuleEnabled(name string, on bool) error {
	m, err := a.Module(name)
	if err != nil {
		return err
	}
	if on && IsUntrusted(m) {
		return fmt.Errorf("%s is a plugin from this workspace that you have not trusted yet: trust it first", name)
	}
	f, _, err := readModules()
	if err != nil {
		return err
	}
	if f == nil {
		f = modulesFile{}
	}
	key := a.workspaceKey()
	if f[key] == nil {
		f[key] = map[string]bool{}
	}
	f[key][name] = on
	b, _ := json.MarshalIndent(f, "", "  ")
	if err := os.MkdirAll(filepath.Dir(ModulesPath()), 0o700); err != nil {
		return err
	}
	if err := control.WriteFileAtomic(ModulesPath(), append(b, '\n'), 0o600); err != nil {
		return err
	}
	_ = control.WriteFileAtomic(ModulesPath()+".good", append(b, '\n'), 0o600) // the last good copy
	return nil
}

// ModuleRow is one line of the module store.
type ModuleRow struct {
	Name, Label, Description string
	Plugin, Untrusted        bool
	On                       bool
	HasAccounts              bool
	Selected                 string // the starred account's name
	SelectedVia              string // how it signs in: the source and the identity
	More                     int    // other accounts
	Found                    int    // found on this machine, not connected
	Note                     string // "needs a kubeconfig", "turn on to use it"
	None                     string // the module's own words when it found no account
}

// ModuleStore lists every module the AI could use: the built-ins and the
// plugins installed here. No online catalogue.
func (a *App) ModuleStore() []ModuleRow {
	var out []ModuleRow
	for _, mod := range a.Modules() {
		in := mod.Info()
		r := ModuleRow{Name: in.Name, Label: ModuleLabel(in.Name), Description: in.Description, Plugin: in.External, Untrusted: IsUntrusted(mod)}
		if !r.Untrusted {
			r.On = a.ModuleEnabled(in.Name)
			if accts, err := a.Accounts(in.Name); err == nil && a.HasConnections(in.Name) {
				r.HasAccounts = true
				for _, ac := range accts {
					switch {
					case !ac.Connected:
						r.Found++
					case ac.Selected:
						r.Selected = ac.Name
						r.SelectedVia = strings.TrimSpace(strings.TrimSuffix(strings.SplitN(ac.Source, ",", 2)[0], "") + " " + ac.Identity)
					default:
						r.More++
					}
				}
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Plugin != out[j].Plugin {
			return !out[i].Plugin
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// UseAccount makes an account the one the AI uses on this machine: a found
// one is connected first (the caller asked for it, so that is the consent).
func (a *App) UseAccount(acc Account, ask string) error {
	conn, _, err := a.ConnectAccount(acc, ask)
	if err != nil {
		return err
	}
	return a.SetDefaultConnection(acc.Module, conn)
}
