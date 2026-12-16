package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// FieldOption is one suggested value for a role spec field (see
// module.FieldOptioner).
type FieldOption = module.FieldOption

// fieldOptionsTimeout bounds one FieldOptions call: a slow or unreachable
// cloud must not freeze a form. It is a var so tests can shorten it.
var fieldOptionsTimeout = 5 * time.Second

type fieldOptionCache struct {
	mu sync.Mutex
	m  map[string][]FieldOption
}

// FieldOptionFields lists the role spec fields of a module that have
// suggestions (none for modules that do not implement module.FieldOptioner).
func (a *App) FieldOptionFields(moduleName string) []string {
	m, err := a.Module(moduleName)
	if err != nil || IsUntrusted(m) {
		return nil
	}
	if fo, ok := module.AsFieldOptioner(m); ok {
		return fo.OptionFields()
	}
	return nil
}

// FieldOptions lists suggested values for one role spec field of a module,
// for a front end to offer as a list. It asks the cloud (5 seconds at most)
// and remembers a successful answer for the rest of the session; a failure is
// returned (and not remembered) so the caller can fall back to free text and
// show why. A module without suggestions for the field returns nil, nil.
func (a *App) FieldOptions(ctx context.Context, moduleName, field string) ([]FieldOption, error) {
	m, err := a.Module(moduleName)
	if err != nil {
		return nil, err
	}
	if IsUntrusted(m) {
		return nil, nil
	}
	fo, ok := module.AsFieldOptioner(m)
	if !ok {
		return nil, nil
	}
	known := false
	for _, f := range fo.OptionFields() {
		known = known || f == field
	}
	if !known {
		return nil, nil
	}
	key := moduleName + "\x00" + field + "\x00" + a.configHash(moduleName)
	a.fieldOpts.mu.Lock()
	if v, ok := a.fieldOpts.m[key]; ok {
		a.fieldOpts.mu.Unlock()
		return append([]FieldOption(nil), v...), nil
	}
	a.fieldOpts.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, fieldOptionsTimeout)
	defer cancel()
	env := a.Env(moduleName, nil)
	env.Ctx = ctx
	type res struct {
		o   []FieldOption
		err error
	}
	ch := make(chan res, 1)
	go func() { o, err := fo.FieldOptions(env, field); ch <- res{o, err} }()
	select {
	case r := <-ch:
		if r.err != nil {
			return r.o, r.err
		}
		a.fieldOpts.mu.Lock()
		if a.fieldOpts.m == nil {
			a.fieldOpts.m = map[string][]FieldOption{}
		}
		a.fieldOpts.m[key] = r.o
		a.fieldOpts.mu.Unlock()
		return append([]FieldOption(nil), r.o...), nil
	case <-ctx.Done():
		return nil, fmt.Errorf("no answer from %s in %s", moduleName, fieldOptionsTimeout)
	}
}

// ResolveFieldOption tries again to fill in a choice that FieldOptions marked
// Unresolved (for AWS, a profile whose account could not be read). It returns
// the choice unchanged when the module cannot resolve it, and the error when
// resolving fails. A choice with a Confirm question is refused unless allowRun
// says the user agreed to what the question names.
func (a *App) ResolveFieldOption(ctx context.Context, moduleName, field string, o FieldOption, allowRun bool) (FieldOption, error) {
	m, err := a.Module(moduleName)
	if err != nil {
		return o, err
	}
	r, ok := m.(module.FieldResolver)
	if !ok || !o.Unresolved || IsUntrusted(m) {
		return o, nil
	}
	ctx, cancel := context.WithTimeout(ctx, fieldOptionsTimeout)
	defer cancel()
	env := a.Env(moduleName, nil)
	env.Ctx = ctx
	if o.Confirm != "" && !allowRun {
		return o, fmt.Errorf("%s: looking it up needs explicit consent: %s", o.Value, o.Confirm)
	}
	return r.ResolveOption(env, field, o, allowRun)
}

// AddConfigEntry appends e to the list modules.<module>.<e.Key> in
// agentctl.yaml (the same write as `agentctl config set`), for a choice that
// needs a settings entry first. An entry with the same name is an error.
func (a *App) AddConfigEntry(moduleName string, e module.ConfigEntry) error {
	m, err := a.Module(moduleName)
	if err != nil {
		return err
	}
	list, _ := a.WS.ModuleConfig(moduleName)[e.Key].([]any)
	if c, ok := m.(module.ConfigEntryChecker); ok {
		if err := c.CheckConfigEntry(e.Key, e.Entry, module.Maps(map[string]any{e.Key: list}, e.Key)); err != nil {
			return err
		}
	}
	for _, x := range list {
		if mm, ok := x.(map[string]any); ok && e.Entry["name"] != nil && mm["name"] == e.Entry["name"] {
			return fmt.Errorf("modules.%s.%s already has %v", moduleName, e.Key, e.Entry["name"])
		}
	}
	raw, err := json.Marshal(append(append([]any(nil), list...), e.Entry))
	if err != nil {
		return err
	}
	_, err = a.ConfigSet("modules."+moduleName+"."+e.Key, string(raw))
	a.fieldOpts.mu.Lock()
	a.fieldOpts.m = nil // the choices changed
	a.fieldOpts.mu.Unlock()
	return err
}

// configHash identifies the workspace config the choices were computed from:
// agentctl.yaml on disk (an edit made elsewhere changes it) and the module's
// config in memory. A changed hash is a cache miss.
func (a *App) configHash(moduleName string) string {
	h := sha256.New()
	if b, err := os.ReadFile(filepath.Join(a.WS.Dir, workspace.ConfigFile)); err == nil {
		h.Write(b)
	}
	if b, err := json.Marshal(a.WS.ModuleConfig(moduleName)); err == nil {
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
