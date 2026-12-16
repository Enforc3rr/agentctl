package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// Role edits from the roles screen: add and remove permissions (e), delete
// (d), bind to an agent (b).

type roleEditMsg struct {
	f       *form
	role    string
	sig     string
	add     []string
	remove  []string
	unknown []app.UnknownPermission
	err     error
}

func (m *Model) selectedRole() string {
	if m.st == nil || m.roles.cursor >= len(m.st.Roles) {
		return ""
	}
	return m.st.Roles[m.roles.cursor].Name
}

func (m *Model) roleEditForm(role string) {
	f := newForm("Edit permissions of " + role)
	f.intro = []string{"Separate permissions with spaces (quote one that has spaces). Then run sync (Y) to apply to bound agents."}
	f.add("add", "s3:GetObject s3:ListBucket", "checked against the catalogue; github: name:level replaces the old level", false)
	f.add("remove", "s3:PutObject", "a permission the role does not have is an error", false)
	f.submit = func() tea.Cmd {
		add, e1 := splitCommand(f.value(0))
		rem, e2 := splitCommand(f.value(1))
		if e1 != nil || e2 != nil {
			f.err = "unbalanced quote"
			return nil
		}
		if len(add)+len(rem) == 0 {
			f.err = "nothing to add or remove"
			return nil
		}
		sig := f.signature()
		if f.confirmed == sig || len(add) == 0 {
			return m.applyRoleEdit(f, role, add, rem, "")
		}
		f.busy = true
		a := m.app
		return m.startBusy("checking permissions…", func() tea.Msg {
			type res struct {
				u   []app.UnknownPermission
				err error
			}
			ch := make(chan res, 1)
			go func() { u, err := a.CheckAddedPermissions(role, add); ch <- res{u, err} }()
			select {
			case r := <-ch:
				return roleEditMsg{f, role, sig, add, rem, r.u, r.err}
			case <-time.After(checkTimeout):
				return roleEditMsg{f, role, sig, add, rem, nil, fmt.Errorf("timed out after %s", checkTimeout)}
			}
		})
	}
	m.form = f
}

func (m *Model) applyRoleEdit(f *form, role string, add, rem []string, warn string) tea.Cmd {
	f.busy = true
	return m.startBusy("editing "+role+"…", func() tea.Msg {
		_, bound, err := m.app.EditRolePermissions(role, add, rem)
		text := fmt.Sprintf("Edited %s: +%d -%d permission(s).", role, len(add), len(rem))
		if bound > 0 {
			text += fmt.Sprintf(" %d agent(s) are bound: run sync (Y) to apply.", bound)
		}
		if warn != "" {
			text += " (" + warn + ")"
		}
		return formDoneMsg{f: f, id: scrRoles, text: text, err: err}
	})
}

func (m *Model) onRoleEdit(msg roleEditMsg) tea.Cmd {
	if m.form != msg.f {
		m.clearBusy("checking permissions…")
		return nil
	}
	f := msg.f
	switch {
	case msg.err != nil:
		m.busy = ""
		return m.applyRoleEdit(f, msg.role, msg.add, msg.remove, "could not check permissions: "+msg.err.Error())
	case len(msg.unknown) > 0:
		m.busy, f.busy = "", false
		var lines []string
		for _, u := range msg.unknown {
			lines = append(lines, u.Describe())
		}
		f.err = strings.Join(lines, "\n") + "\nFix them, or press ctrl+s again to save anyway."
		f.confirmed = msg.sig
		return nil
	}
	m.busy = ""
	return m.applyRoleEdit(f, msg.role, msg.add, msg.remove, "")
}

func (m *Model) roleDeleteModal(role string) {
	m.confirmModal("Delete role "+role+"?", []string{"Only a role no agent is bound to can be deleted."}, "delete", func() tea.Cmd {
		return m.startBusy("deleting "+role+"…", opCmd("Deleted role "+role+".", func() error { return m.app.DeleteRole(role) }))
	})
}

func (m *Model) roleBindPicker(role string) {
	if m.st == nil {
		return
	}
	var names []string
	for _, a := range m.st.Agents {
		names = append(names, a.Name)
	}
	m.pickModal("Give role "+role+" to which agent?", nil, names, func(agent string) tea.Cmd {
		return m.startBusy("checking what giving "+role+" to "+agent+" changes…", bindPlanCmd(m.app, agent, role))
	})
}

// rolesExtraKey handles e, d and b on the roles screen.
func (m *Model) rolesExtraKey(k string) bool {
	role := m.selectedRole()
	if role == "" || m.busy != "" {
		return false
	}
	switch k {
	case "e":
		m.roleEditForm(role)
	case "d":
		m.roleDeleteModal(role)
	case "b":
		m.roleBindPicker(role)
	default:
		return false
	}
	return true
}

// withRole runs fn with the role the roles screen has selected right now, or,
// from any other screen, asks which role (the roles cursor may be stale).
func (m *Model) withRole(fn func(role string) tea.Cmd) tea.Cmd {
	if m.screen == scrRoles {
		if r := m.selectedRole(); r != "" {
			return fn(r)
		}
	}
	if m.st == nil || len(m.st.Roles) == 0 {
		m.setFlash(false, "no roles yet: press n on the roles screen to create one")
		return nil
	}
	var names []string
	for _, r := range m.st.Roles {
		names = append(names, r.Name)
	}
	m.pickModal("Which role?", nil, names, fn)
	return nil
}

func init() {
	roleAction := func(name, key string, fn func(m *Model, role string)) {
		registerAction(Action{Name: name, Group: "Roles", Key: "R, " + key, Run: func(m *Model) tea.Cmd {
			return m.withRole(func(role string) tea.Cmd { fn(m, role); return nil })
		}})
	}
	roleAction("Role: edit permissions (add and remove)", "e", func(m *Model, r string) { m.roleEditForm(r) })
	roleAction("Role: delete", "d", func(m *Model, r string) { m.roleDeleteModal(r) })
	roleAction("Role: bind to an agent", "b", func(m *Model, r string) { m.roleBindPicker(r) })
	registerAction(Action{Name: "Role: new", Group: "Roles", Key: "R, n", Run: func(m *Model) tea.Cmd {
		cmd := m.open(scrRoles)
		return tea.Batch(cmd, m.startBusy("loading modules…", roleModulesCmd(m.app)))
	}})
}
