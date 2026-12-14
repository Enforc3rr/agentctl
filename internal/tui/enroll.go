package tui

// enrollModal issues a one-time join token for a remote agent and shows the
// command to run on the remote machine. The token is shown once and is not
// kept anywhere else; closing the modal and pressing e again voids it.
func (m *Model) enrollModal(name string) {
	e, err := m.app.Enroll(name, 0, "", false)
	if err != nil {
		m.setFlash(false, "%v", err)
		return
	}
	m.modal = &modal{
		title: "Enrol " + name,
		body: []string{
			"Run this once on the remote machine (valid until " + e.Expires.Local().Format("15:04:05") + "):",
			"",
			e.Command,
			"",
			"Send it over a channel you trust. Pressing e again voids this token.",
		},
		opts: []option{{"c", "close", nil}},
	}
}
