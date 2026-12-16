package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

// TEMPORARY (PR #33): until the role-builder PR (#34) lands its own
// openNewRole in create.go, this wraps today's "New <module> role" form.
// Whoever merges second deletes this file.

// newRoleHooks holds the callback of each open role form.
var newRoleHooks = map[*form]func(role string) tea.Cmd{}

// openNewRole opens role creation for module and calls onCreated with the new
// role's name once it is created. Nothing is called when it is cancelled.
func (m *Model) openNewRole(module string, onCreated func(role string) tea.Cmd) tea.Cmd {
	for _, mod := range m.app.Modules() {
		if in := mod.Info(); in.Name == module {
			m.newRoleForm(in)
			f := m.form
			newRoleHooks[f] = onCreated
			f.onClose = func() tea.Cmd { delete(newRoleHooks, f); return nil } // cancelled
			return nil
		}
	}
	m.setFlash(false, "no module %s", module)
	return nil
}

// shimRoleCreated finishes a role created through openNewRole; other role
// forms are left to the roles screen.
func (m *Model) shimRoleCreated(msg roleCreatedMsg) (tea.Cmd, bool) {
	hook, ok := newRoleHooks[msg.f]
	if !ok {
		return nil, false
	}
	m.busy = ""
	if msg.err != nil {
		delete(newRoleHooks, msg.f)
		if m.form == msg.f {
			msg.f.busy = false
			msg.f.err = msg.err.Error()
			newRoleHooks[msg.f] = hook // stay open: fix and try again
		} else {
			m.setFlash(false, "%v", msg.err)
		}
		return nil, true
	}
	delete(newRoleHooks, msg.f)
	if m.form == msg.f {
		m.form = nil
	}
	text := fmt.Sprintf("Created %s role %s.", msg.module, msg.name)
	if msg.warn != "" {
		text = fmt.Sprintf("Created %s role %s (warning: %s).", msg.module, msg.name, msg.warn)
	}
	m.setFlash(true, "%s", text)
	return tea.Batch(loadCmd(m.app), hook(msg.name)), true
}
