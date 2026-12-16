package module

// FieldOption is one choice a module offers for a role spec field: Value is
// what goes into the spec, Label what the user sees, Hint where it came from.
type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
	Hint  string `json:"hint,omitempty"`
	// Unresolved marks a choice whose value is not known yet (a profile whose
	// account could not be read): ResolveOption tries again when it is picked.
	Unresolved bool `json:"unresolved,omitempty"`
	// Confirm, when set, is a question the front end must get a yes to before
	// resolving the choice (resolving runs the profile's credentials command
	// or login).
	Confirm string `json:"confirm,omitempty"`
	// Needs is a config entry that must exist before the value works; the
	// front end asks (Question) and adds it when the user agrees.
	Needs *ConfigEntry `json:"needs,omitempty"`
}

// ConfigEntry is an element to append to the list modules.<module>.<Key>.
type ConfigEntry struct {
	Key      string         `json:"key"`
	Entry    map[string]any `json:"entry"`
	Question string         `json:"question"`
}

// FieldResolver is an optional interface of a FieldOptioner: it tries again
// to fill in an Unresolved choice.
type FieldResolver interface {
	// ResolveOption looks the choice up. allowRun is the user's explicit yes to
	// running what that takes (a credentials command, a login): a choice with
	// a Confirm question must be refused without it.
	ResolveOption(env *Env, field string, o FieldOption, allowRun bool) (FieldOption, error)
}

// FieldOptioner is an optional interface: a module that implements it can
// suggest values for some of its role spec fields (for AWS the configured accounts
// and the local AWS profiles), so a front end can offer a list instead of a
// blank text field. Suggestions are never required: the user may still type
// any value. Only built-in modules take part for now (plugins are not asked).
type FieldOptioner interface {
	// OptionFields names the spec fields FieldOptions can answer for.
	OptionFields() []string
	// FieldOptions lists the choices for one of those fields. It may call
	// the cloud; env.Ctx carries the caller's deadline.
	FieldOptions(env *Env, field string) ([]FieldOption, error)
}

// AsFieldOptioner returns m's FieldOptioner, or false. *External deliberately
// has none.
func AsFieldOptioner(m Module) (FieldOptioner, bool) {
	if _, ok := m.(*External); ok {
		return nil, false
	}
	f, ok := m.(FieldOptioner)
	return f, ok
}

// ConfigEntryChecker is an optional interface: it validates an entry before
// a front end appends it to the list modules.<module>.<key>. existing are
// the entries already there.
type ConfigEntryChecker interface {
	CheckConfigEntry(key string, entry map[string]any, existing []map[string]any) error
}
