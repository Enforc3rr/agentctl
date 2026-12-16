package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"filippo.io/age"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// The first-run wizard: three screens, all registered like any other.
//
//	welcome    explains agentctl, creates the workspace (and the identity)
//	checklist  what to do next; items link to screens that other PRs add
//	notmember  the identity cannot decrypt this workspace: how to get added
const (
	scrWelcome   screen = "welcome"
	scrChecklist screen = "checklist"
	scrNotMember screen = "notmember"
)

// ChecklistItem is one row of the "Next" checklist. It is enabled when a
// screen with id Screen is registered; until then it shows "coming soon".
// A screen that implements a step calls registerChecklist in its init() (or
// simply registers the screen the row already points at).
type ChecklistItem struct {
	ID     string
	Label  string // "connect a module"
	Hint   string // one line under it
	Screen screen // opened with enter when registered
	Order  int
}

var checklist = map[string]ChecklistItem{}

// registerChecklist adds or replaces an item (by ID).
func registerChecklist(it ChecklistItem) { checklist[it.ID] = it }

func init() {
	// The steps #25 builds. Their screens do not exist yet, so they read
	// "coming soon"; registering a screen with these ids enables them.
	registerChecklist(ChecklistItem{ID: "module", Label: "connect a module", Hint: "AWS, GCP, GitHub or Kubernetes: where agents get permissions", Screen: "settings", Order: 10})
	registerChecklist(ChecklistItem{ID: "apikey", Label: "add an API key", Hint: "for managed Claude Code, Codex or BYOK agents", Screen: "settings", Order: 20})
	registerChecklist(ChecklistItem{ID: "launch", Label: "launch an agent", Hint: "create one and start it in its sandbox", Screen: "launch", Order: 30})
}

// checklistItems lists the items in order.
func checklistItems() []ChecklistItem {
	out := make([]ChecklistItem, 0, len(checklist))
	for _, it := range checklist {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (it ChecklistItem) enabled() bool { _, ok := screens[it.Screen]; return ok }

type wizardState struct {
	info    app.SetupInfo
	created *app.NewWorkspaceResult // set once the workspace exists
	keyOnly bool                    // identity created for an existing workspace
	idPath  string
	idNew   bool
	pubKey  string
	err     string
	cursor  int // checklist
	retry   bool
}

func wizState(m *Model) *wizardState {
	return stateOf(m, scrWelcome, func() *wizardState { return &wizardState{} })
}

// Setup messages.
type (
	wizCreatedMsg struct {
		f   *form
		res *app.NewWorkspaceResult
		err error
	}
	wizIdentityMsg struct {
		path    string
		created bool
		key     string
		err     error
	}
	wizOpenedMsg struct {
		a   *app.App
		err error
	}
)

// NewSetup builds the model of the first-run wizard.
func NewSetup(info app.SetupInfo) *Model {
	m := New(nil)
	m.setup = true
	ws := wizState(m)
	ws.info = info
	m.screen = scrWelcome
	m.anim.seenScr = scrWelcome
	return m
}

func init() {
	register(wizardWelcome{})
	register(wizardChecklist{})
	register(wizardNotMember{})
}

// ---------- welcome ----------

type wizardWelcome struct{}

func (wizardWelcome) ID() screen          { return scrWelcome }
func (wizardWelcome) Title(*Model) string { return "welcome" }
func (wizardWelcome) Init(*Model) tea.Cmd { return nil }
func (wizardWelcome) Keys() []OpenKey     { return nil }
func (wizardWelcome) Help() []HelpRow     { return nil }
func (wizardWelcome) Root() bool          { return true }
func (wizardWelcome) Headed() bool        { return true }

func (wizardWelcome) Msg(m *Model, msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case wizCreatedMsg:
		return m.onWizCreated(msg), true
	case wizIdentityMsg:
		return m.onWizIdentity(msg), true
	case wizOpenedMsg:
		return m.onWizOpened(msg), true
	}
	return nil, false
}

func (wizardWelcome) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := wizState(m)
	if w.created != nil {
		if k.String() == "enter" {
			return m, m.adopt(w.created.App, scrChecklist)
		}
		return m, nil
	}
	if w.info.WorkspaceDir != "" {
		switch k.String() {
		case "enter", "c":
			return m, m.startBusy("creating your identity…", func() tea.Msg {
				id, created, err := workspace.EnsureIdentity()
				if err != nil {
					return wizIdentityMsg{err: err}
				}
				p, _ := workspace.IdentityPath()
				return wizIdentityMsg{path: p, created: created, key: id.Recipient().String()}
			})
		}
		return m, nil
	}
	switch k.String() {
	case "enter", "c":
		m.wizardForm(w.info.Dir)
	case "p":
		m.wizardForm("")
	}
	return m, nil
}

func (wizardWelcome) View(m *Model) (string, string) {
	w := wizState(m)
	var b strings.Builder
	switch {
	case w.created != nil:
		c := w.created
		b.WriteString(okStyle.Render("Workspace created") + "\n\n")
		fmt.Fprintf(&b, "  name       %s\n  folder     %s\n  your key   %s\n\n", c.App.WS.Config.Name, c.App.WS.Dir, c.PublicKey)
		if c.IdentityCreated {
			b.WriteString("I also created your identity at\n  " + c.IdentityPath + "\n")
		} else {
			b.WriteString("Your identity (already existed) is at\n  " + c.IdentityPath + "\n")
		}
		b.WriteString(warnStyle.Render("Back this file up. It decrypts every workspace you belong to. If you lose it and\nyou are the only member, the encrypted state cannot be recovered. Never commit it.") + "\n")
		if c.GitignoreErr != nil {
			b.WriteString("\n" + errStyle.Render("Could not add .agentctl/ to .gitignore ("+c.GitignoreErr.Error()+"): add it by hand.") + "\n")
		}
		return b.String(), hints("enter", "continue", "ctrl+c", "quit")
	case w.info.WorkspaceDir != "":
		b.WriteString(titleStyle.Render("Welcome to agentctl") + "\n\n")
		b.WriteString("There is a workspace in " + w.info.WorkspaceDir + ",\nbut this machine has no identity (key) yet.\n\n")
		b.WriteString("An identity is a private key. Create one, then send your public key to a teammate\nwho adds you to the workspace.\n")
		if w.err != "" {
			b.WriteString("\n" + errStyle.Render(w.err) + "\n")
		}
		return b.String(), hints("enter", "create my identity", "q", "quit")
	}
	b.WriteString(titleStyle.Render("Welcome to agentctl") + "\n\n")
	b.WriteString(dimStyle.Render("agentctl manages your AI agents (Claude Code, Codex, your own) and what each one") + "\n")
	b.WriteString(dimStyle.Render("may do in AWS, GCP, GitHub and Kubernetes, as reusable roles. It runs each agent in a sandbox.") + "\n\n")
	b.WriteString("There is no agentctl workspace in " + dimStyle.Render(w.info.Dir) + " or above it.\n")
	b.WriteString(dimStyle.Render("A workspace is a folder with agentctl.yaml and an encrypted state.age; keep it in a git repo to share it.") + "\n\n")
	b.WriteString(keycap("enter") + " " + footerStyle.Render("create a workspace here") + "\n\n")
	b.WriteString(keycap("p") + " " + footerStyle.Render("create it in another folder") + "\n")
	if w.err != "" {
		b.WriteString("\n" + errStyle.Render("✕ "+w.err) + "\n")
	}
	return b.String(), hints("enter", "create here", "p", "other folder", "q", "quit")
}

// wizardForm asks for the workspace details. dir "" asks for the folder too.
func (m *Model) wizardForm(dir string) {
	w := wizState(m)
	f := newForm("New workspace")
	f.intro = []string{"Creates agentctl.yaml and state.age (the same as `agentctl init`)."}
	folder := f.add("folder", "", "where to create it; made if missing", true)
	folder.in.SetValue(dir)
	if dir == "" {
		folder.in.SetValue(w.info.Dir)
	}
	base := filepath.Base(folder.in.Value())
	f.add("name", base, "workspace name (empty: the folder name)", false)
	f.add("your name", workspace.DefaultUser(), "how you appear in the team list (empty: $USER)", false)
	f.addChoice("runtime", "default runtime for new agents: local runs a process on this machine; docker needs Docker", "local", "docker")
	img := f.add("image", "alpine:3", "default container image (docker runtime only)", false)
	img.in.SetValue("alpine:3")
	f.submit = func() tea.Cmd {
		o := app.NewWorkspaceOpts{Dir: f.value(0), Name: f.value(1), Member: f.value(2), Runtime: f.value(3), Image: f.value(4)}
		o.Dir = expandHome(o.Dir)
		if abs, err := filepath.Abs(o.Dir); err == nil {
			o.Dir = abs
		}
		f.busy = true
		return m.startBusy("creating the workspace…", func() tea.Msg {
			res, err := app.CreateWorkspace(m.ctx(), o)
			return wizCreatedMsg{f, res, err}
		})
	}
	m.form = f
	if dir != "" {
		// Cursor on the name: the folder is already right.
		_ = f.setFocus(1)
	}
}

func (m *Model) onWizCreated(msg wizCreatedMsg) tea.Cmd {
	m.busy = ""
	w := wizState(m)
	if msg.err != nil {
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.err.Error()
		} else {
			w.err = msg.err.Error()
		}
		return nil
	}
	if m.form == msg.f {
		m.form = nil
	}
	w.err = ""
	w.created = msg.res
	return nil
}

func (m *Model) onWizIdentity(msg wizIdentityMsg) tea.Cmd {
	m.busy = ""
	w := wizState(m)
	if msg.err != nil {
		w.err = msg.err.Error()
		return nil
	}
	w.keyOnly, w.idPath, w.idNew, w.pubKey = true, msg.path, msg.created, msg.key
	return m.open(scrNotMember)
}

// ---------- checklist ----------

type wizardChecklist struct{}

func (wizardChecklist) ID() screen          { return scrChecklist }
func (wizardChecklist) Title(*Model) string { return "next steps" }
func (wizardChecklist) Init(m *Model) tea.Cmd {
	wizState(m).cursor = 0
	return nil
}
func (wizardChecklist) Keys() []OpenKey { return nil }
func (wizardChecklist) Help() []HelpRow { return nil }
func (wizardChecklist) Root() bool      { return true }

func (wizardChecklist) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := wizState(m)
	items := checklistItems()
	n := len(items) + 1 // the last row goes to the agents screen
	switch k.String() {
	case "up", "k":
		if w.cursor > 0 {
			w.cursor--
		}
	case "down", "j":
		if w.cursor < n-1 {
			w.cursor++
		}
	case "enter":
		if w.cursor >= len(items) {
			return m, m.open(scrAgents)
		}
		if it := items[w.cursor]; it.enabled() {
			return m, m.open(it.Screen)
		}
		m.setFlash(false, "%s is coming soon", items[w.cursor].Label)
	case "esc":
		return m, m.open(scrAgents)
	}
	return m, nil
}

func (wizardChecklist) Headed() bool { return true }

func (wizardChecklist) View(m *Model) (string, string) {
	w := wizState(m)
	var b strings.Builder
	b.WriteString(titleStyle.Render("You are set up") + "   " + dimStyle.Render("Next steps") + "\n\n")
	items := checklistItems()
	var rows [][]string
	for i, it := range items {
		label := fmt.Sprintf("%d. %s", i+1, it.Label)
		if !it.enabled() {
			label += " (coming soon)"
		}
		rows = append(rows, []string{label, it.Hint})
	}
	rows = append(rows, []string{"Go to the agents screen", "create an agent with n; everything here is also on the command line (agentctl --help)"})
	off := 0
	b.WriteString(m.table(tableSpec{
		id: "checklist", head: []string{"Step", "About"}, rows: rows, max: []int{34, 100}, sel: w.cursor, offset: &off, visible: max(1, m.bodyHeight()-2),
		cell: func(r, c int, txt string, base lipgloss.Style) string {
			if r < len(items) && !items[r].enabled() {
				return base.Foreground(faint).Render(txt)
			}
			if c == 0 {
				return base.Render(txt)
			}
			return base.Foreground(muted).Render(txt)
		},
	}))
	return b.String(), hints("enter", "open", "↑/↓", "move", "q", "quit")
}

// ---------- not a member ----------

type wizardNotMember struct{}

func (wizardNotMember) ID() screen          { return scrNotMember }
func (wizardNotMember) Title(*Model) string { return "not a member" }
func (wizardNotMember) Init(*Model) tea.Cmd { return nil }
func (wizardNotMember) Keys() []OpenKey     { return nil }
func (wizardNotMember) Help() []HelpRow     { return nil }
func (wizardNotMember) Root() bool          { return true }
func (wizardNotMember) Headed() bool        { return true }

func (wizardNotMember) Update(m *Model, k tea.KeyMsg) (tea.Model, tea.Cmd) {
	w := wizState(m)
	if k.String() != "r" {
		return m, nil
	}
	w.err = ""
	if m.app != nil {
		return m, loadCmd(m.app)
	}
	// An identity was just created for a workspace found on disk: try to open
	// it (a teammate may have added the key and you pulled).
	dir := w.info.WorkspaceDir
	ctx := m.ctx()
	return m, m.startBusy("checking…", func() tea.Msg {
		a, err := app.OpenAt(ctx, dir)
		if err == nil {
			_, err = a.Load()
		}
		return wizOpenedMsg{a, err}
	})
}

func (m *Model) onWizOpened(msg wizOpenedMsg) tea.Cmd {
	m.busy = ""
	w := wizState(m)
	if msg.err != nil {
		var nim *age.NoIdentityMatchError
		if errors.As(msg.err, &nim) {
			w.err = "Still not a member. Send the key above to a teammate, then pull their change and press r."
		} else {
			w.err = msg.err.Error()
		}
		return nil
	}
	return m.adopt(msg.a, scrAgents)
}

func (wizardNotMember) View(m *Model) (string, string) {
	w := wizState(m)
	key, ws, name := w.pubKey, w.info.WorkspaceDir, ""
	if m.app != nil {
		key, ws, name = m.app.WS.PublicKey(), m.app.WS.Dir, m.app.WS.Config.Name
	}
	who := workspace.DefaultUser()
	var b strings.Builder
	b.WriteString(titleStyle.Render("You are not a member of this workspace yet") + "\n\n")
	if name != "" {
		b.WriteString("Workspace " + name + " in " + ws + "\n")
	} else {
		b.WriteString("Workspace in " + ws + "\n")
	}
	b.WriteString("is encrypted to its team's keys, and your key is not one of them.\n\n")
	b.WriteString("Send this public key to a teammate (it is safe to share):\n\n")
	b.WriteString("  " + keyStyle.Render(key) + "\n\n")
	b.WriteString("They run, in the workspace:\n\n")
	b.WriteString("  agentctl team add " + who + " " + key + "\n\n")
	b.WriteString("and commit the changed agentctl.yaml and state.age. Pull it, then press r.\n")
	if w.idNew && w.idPath != "" {
		b.WriteString("\n" + warnStyle.Render("Your new identity is at "+w.idPath+". Back it up; never share it or commit it.") + "\n")
	}
	if w.err != "" {
		b.WriteString("\n" + errStyle.Render(w.err) + "\n")
	}
	return b.String(), hints("r", "check again", "q", "quit")
}

// ---------- shared ----------

// ctx is the context for commands that need one.
func (m *Model) ctx() context.Context {
	if m.app != nil && m.app.Ctx != nil {
		return m.app.Ctx
	}
	return context.Background()
}

// adopt makes a (just created or opened) workspace the one the TUI works on,
// opens screen next, and starts loading and the built-in serve.
func (m *Model) adopt(a *app.App, next screen) tea.Cmd {
	m.app = a
	hookWarnings(a)
	if m.serveAuto { // the log goes to the workspace now that it exists
		if os.MkdirAll(a.WS.LocalPath(), 0o700) == nil {
			m.logRestore = append(m.logRestore, quietStderr(a.WS.LocalPath("tui.log")))
		}
	}
	m.setup = false
	m.st, m.loadErr = nil, nil
	cmds := []tea.Cmd{m.open(next), loadCmd(a), tickCmd()}
	if m.serveAuto {
		cmds = append(cmds, serveStartCmd(a))
	}
	return tea.Batch(cmds...)
}

// expandHome turns a leading ~ into the home folder.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~"+string(filepath.Separator)) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}
