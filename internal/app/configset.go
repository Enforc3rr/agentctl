package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// ConfigSet sets one configuration key from text (what `agentctl config set`
// and the TUI settings forms call). raw parses as YAML (see ParseSpecValue).
// control.* keys are per machine (.agentctl/control.json) and report
// perMachine = true; everything else is written to agentctl.yaml.
func (a *App) ConfigSet(key, raw string) (perMachine bool, err error) {
	v := NormalizeSpec(ParseSpecValue(raw))
	parts := strings.Split(key, ".")
	if parts[0] == "control" {
		return true, a.setControl(parts, v)
	}
	return false, a.WS.UpdateConfig(func(cfg *workspace.Config) error {
		switch {
		case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "default":
			s := fmt.Sprint(v)
			if _, err := runtime.Get(s); err != nil {
				return err
			}
			cfg.Runtime.Default = s
		case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "docker_image":
			cfg.Runtime.DockerImage = fmt.Sprint(v)
		case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "agentctl_binary":
			cfg.Runtime.AgentctlBinary = fmt.Sprint(v)
		case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "container_user":
			cfg.Runtime.ContainerUser = fmt.Sprint(v)
		case parts[0] == "runtime" && len(parts) == 2 && parts[1] == "read_only_root":
			b, err := strconv.ParseBool(fmt.Sprint(v))
			if err != nil {
				return fmt.Errorf("runtime.read_only_root must be true or false")
			}
			cfg.Runtime.ReadOnlyRoot = &b
		case parts[0] == "clock_in" && len(parts) == 2 && parts[1] == "interval":
			d, err := time.ParseDuration(fmt.Sprint(v))
			if err != nil || d <= 0 {
				return fmt.Errorf("clock_in.interval must be a duration like 30s or 1m")
			}
			cfg.ClockIn.Interval = fmt.Sprint(v)
		case parts[0] == "clock_in" && len(parts) == 2 && parts[1] == "token_grace":
			d, err := time.ParseDuration(fmt.Sprint(v))
			if err != nil || d <= 0 {
				return fmt.Errorf("clock_in.token_grace must be a duration like 10m or 1h")
			}
			cfg.ClockIn.TokenGrace = fmt.Sprint(v)
		case parts[0] == "tui" && len(parts) == 2 && parts[1] == "serve":
			s := fmt.Sprint(v)
			if s != workspace.ServeAuto && s != workspace.ServeOff && s != workspace.ServeBackground {
				return fmt.Errorf("tui.serve must be auto, off or background")
			}
			cfg.TUI.Serve = s
		case parts[0] == "tui" && len(parts) == 2 && parts[1] == "animations":
			s := fmt.Sprint(v)
			if s != "on" && s != "off" {
				return fmt.Errorf("tui.animations must be on or off")
			}
			cfg.TUI.Animations = s
		case parts[0] == "name" && len(parts) == 1:
			cfg.Name = fmt.Sprint(v)
		case parts[0] == "modules" && len(parts) >= 3:
			mc := cfg.Modules[parts[1]]
			if mc == nil {
				mc = map[string]any{}
				cfg.Modules[parts[1]] = mc
			}
			if err := SetPath(mc, parts[2:], v); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		default:
			return fmt.Errorf("unknown key %q (try runtime.default, runtime.docker_image, runtime.agentctl_binary, runtime.read_only_root, runtime.container_user, clock_in.interval, clock_in.token_grace, control.listen, control.tls_hosts, tui.serve, tui.animations, name, modules.<module>.<key>)", key)
		}
		return nil
	})
}

// ConfigUnset removes a module config key (`config unset`): modules.<module>
// or modules.<module>.<key>.
func (a *App) ConfigUnset(key string) error {
	parts := strings.Split(key, ".")
	if parts[0] != "modules" || len(parts) < 2 {
		return fmt.Errorf("only modules.<module>[.<key>] can be unset")
	}
	return a.WS.UpdateConfig(func(cfg *workspace.Config) error {
		if len(parts) == 2 {
			delete(cfg.Modules, parts[1])
			return nil
		}
		m := cfg.Modules[parts[1]]
		for _, p := range parts[2 : len(parts)-1] {
			next, ok := m[p].(map[string]any)
			if !ok {
				return fmt.Errorf("%s not set", key)
			}
			m = next
		}
		delete(m, parts[len(parts)-1])
		return nil
	})
}

const controlKeys = "control.listen, control.tls_hosts, control.tls_cert, control.tls_key, control.tls_ca"

// setControl sets a control.* key (per machine, never in agentctl.yaml).
func (a *App) setControl(parts []string, v any) error {
	if len(parts) != 2 {
		return fmt.Errorf("unknown key %q (try %s)", strings.Join(parts, "."), controlKeys)
	}
	str := fmt.Sprint(v)
	if str == "<nil>" {
		str = ""
	}
	return a.WS.UpdateControl(func(c *workspace.ControlConfig) error {
		switch parts[1] {
		case "listen":
			if str != "" {
				if err := control.CheckListenAddr(str); err != nil {
					return fmt.Errorf("control.listen: %w", err)
				}
			}
			c.Listen = str
		case "tls_hosts":
			hosts, err := toStrings(v)
			if err != nil {
				return fmt.Errorf("control.tls_hosts must be a list of names, e.g. '[build.example.com, 10.0.0.5]'")
			}
			c.TLSHosts = hosts
		case "tls_cert":
			c.TLSCert = str
		case "tls_key":
			c.TLSKey = str
		case "tls_ca":
			c.TLSCA = str
		default:
			return fmt.Errorf("unknown key %q (try %s)", strings.Join(parts, "."), controlKeys)
		}
		return nil
	})
}

// toStrings turns a parsed YAML value (a string or a list) into names.
func toStrings(v any) ([]string, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil, nil
		}
		return []string{strings.TrimSpace(x)}, nil
	case []any:
		var out []string
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("not a string: %v", e)
			}
			out = append(out, strings.TrimSpace(s))
		}
		return out, nil
	}
	return nil, fmt.Errorf("not a list")
}

// SetPath sets a nested key in a config or role-spec map (dotted path as a slice).
func SetPath(m map[string]any, path []string, v any) error {
	if len(path) == 1 {
		m[path[0]] = v
		return nil
	}
	cur, exists := m[path[0]]
	next, ok := cur.(map[string]any)
	if !ok {
		if exists && cur != nil {
			// Turning a scalar or list into a map would silently drop it.
			return fmt.Errorf("%s is %v, not a map: set it as a whole (--set %s=...)", path[0], cur, path[0])
		}
		next = map[string]any{}
		m[path[0]] = next
	}
	return SetPath(next, path[1:], v)
}
