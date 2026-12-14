package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
)

// ProbeTimeout bounds every module credential check.
const ProbeTimeout = 10 * time.Second

// Module check statuses.
const (
	CheckOK   = "ok"
	CheckWarn = "warn"
	CheckFail = "fail"
)

// ModuleCheck is the result of checking one module's configuration and
// credentials (one line of `agentctl doctor`, or the inline result of the TUI
// settings screen).
type ModuleCheck struct {
	Module  string
	Status  string // CheckOK, CheckWarn or CheckFail
	Message string
	Hint    string // how to fix a warn or fail
}

// CheckModule makes the module's cheap authenticated read (see doctor), at
// most ProbeTimeout. m is the module from Module(name); st may be nil.
func (a *App) CheckModule(ctx context.Context, st *model.State, name string, m module.Module) ModuleCheck {
	r := ModuleCheck{Module: name}
	if IsUntrusted(m) {
		r.Status, r.Message, r.Hint = CheckWarn, "untrusted plugin, not run", "agentctl module trust "+name
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	env := a.Env(name, st)
	env.Ctx = ctx
	// AsChecker runs a plugin's info, so it goes inside the timeout too.
	detail, err := withTimeout(ctx, func() (string, error) {
		if c, ok := module.AsChecker(m); ok {
			return c.Check(env)
		}
		info := m.Info()
		if strings.Contains(info.Description, "info failed:") {
			return "", fmt.Errorf("plugin did not answer `info`: %s", info.Description)
		}
		return "loads (plugin declares no `check`: only loading is checked)", nil
	})
	if err != nil {
		r.Status, r.Message = CheckFail, err.Error()
		r.Hint = "check modules." + name + " in agentctl.yaml and your credentials (docs: agentctl module info " + name + ")"
		return r
	}
	r.Status, r.Message = CheckOK, detail
	return r
}

// withTimeout runs f and gives up when ctx ends, even if f ignores ctx.
func withTimeout(ctx context.Context, f func() (string, error)) (string, error) {
	type out struct {
		s   string
		err error
	}
	ch := make(chan out, 1)
	go func() {
		s, err := f()
		ch <- out{s, err}
	}()
	select {
	case o := <-ch:
		return o.s, o.err
	case <-ctx.Done():
		return "", fmt.Errorf("timed out after %s", ProbeTimeout)
	}
}

// ModuleSetting is one config key of a module with its current value, for a
// settings form. The keys come from the module's own Info (the same data
// `agentctl module info` prints), so plugins get a form too.
type ModuleSetting struct {
	module.Field
	// Current is the value in agentctl.yaml as YAML text ("" if unset).
	Current string
}

// ModuleSettings returns the config keys of a module with their current values.
func (a *App) ModuleSettings(name string) ([]ModuleSetting, error) {
	m, err := a.Module(name)
	if err != nil {
		return nil, err
	}
	if IsUntrusted(m) {
		return nil, fmt.Errorf("plugin %s is not trusted on this machine: run `agentctl module trust %s` first", name, name)
	}
	cfg := a.WS.ModuleConfig(name)
	var out []ModuleSetting
	for _, f := range m.Info().Config {
		s := ModuleSetting{Field: f}
		if v, ok := cfg[f.Name]; ok && v != nil {
			s.Current = formatSpecValue(v)
		}
		out = append(out, s)
	}
	return out, nil
}

// SetModuleSetting writes (or, for an empty value, removes) modules.<name>.<key>.
// It is the same code path as `agentctl config set` and `config unset`.
func (a *App) SetModuleSetting(name, key, raw string) error {
	k := "modules." + name + "." + key
	if strings.TrimSpace(raw) == "" {
		if _, ok := a.WS.ModuleConfig(name)[key]; !ok {
			return nil
		}
		return a.ConfigUnset(k)
	}
	_, err := a.ConfigSet(k, raw)
	return err
}

// formatSpecValue renders a config value on one line: text as is, anything
// else as flow-style JSON (which is also valid YAML, so it parses back).
func formatSpecValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	switch v.(type) {
	case map[string]any, []any, []string, map[any]any:
		if b, err := json.Marshal(NormalizeSpec(v)); err == nil {
			return string(b)
		}
	}
	return fmt.Sprint(v)
}
