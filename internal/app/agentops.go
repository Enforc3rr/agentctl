package app

// WriteAgentCredentials issues fresh credentials for every binding of the
// agent and writes them to its credentials folder (`agentctl creds --write`).
// It returns the folder and the number of bindings tried; errs lists the
// bindings that failed (their previous files are kept). The values are never
// returned.
func (a *App) WriteAgentCredentials(ref string) (dir string, attempted int, errs []string, err error) {
	ag, is, err := a.IssueCredentials(ref, "")
	if err != nil {
		return "", 0, nil, err
	}
	errs = is.Errors
	if len(errs) > 0 {
		is.Partial = true // keep files of roles that failed this time
	}
	dir, err = a.WriteCredentials(ag, is)
	return dir, is.Attempted, errs, err
}
