package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Alerts for scheduled agents (#47). A finished scheduled run has a level; the
// rules below say which channels hear about each one.

// Alert levels of a run. A run that errored or timed out is "failed"; one
// without a LEVEL line is "unknown". For routing, failed counts as alert and
// unknown as warning (see AlertClass), so a broken monitor never looks healthy.
const (
	LevelOK      = "ok"
	LevelWarning = "warning"
	LevelAlert   = "alert"
	LevelFailed  = "failed"
	LevelUnknown = "unknown"
)

// Webhook kinds.
const (
	WebhookSlack   = "slack"
	WebhookDiscord = "discord"
	WebhookGeneric = "generic"
)

// WebhookKinds lists the kinds in display order.
var WebhookKinds = []string{WebhookSlack, WebhookDiscord, WebhookGeneric}

// ValidWebhookKind reports whether k is a webhook kind.
func ValidWebhookKind(k string) bool {
	for _, x := range WebhookKinds {
		if x == k {
			return true
		}
	}
	return false
}

// WebhookSecret is the State.Secrets name of a webhook's URL. The URL is a
// credential: it is stored only there, never in agentctl.yaml, logs, errors or
// the audit log, and is never given to an agent.
func WebhookSecret(name string) string { return "webhook/" + name }

// ReservedSecretPrefixes are secret names that belong to agentctl itself:
// `secret set`, the assistant and modules do not touch them.
var ReservedSecretPrefixes = []string{"provider/", "webhook/"}

// IsReservedSecret reports whether a secret name is one of agentctl's own.
func IsReservedSecret(name string) bool {
	for _, p := range ReservedSecretPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// Webhook is a destination for alerts. Its URL is not here: it is the secret
// WebhookSecret(Name).
type Webhook struct {
	Name string `yaml:"name" json:"name"`
	Kind string `yaml:"kind" json:"kind"`
	// AllowPrivate lets the webhook resolve to a private, loopback or link-local
	// address (an internal chat server). Off by default.
	AllowPrivate bool `yaml:"allow_private,omitempty" json:"allow_private,omitempty"`
}

// AlertRoute is where one level goes. Chat means a message in the agent's chat
// and the mark in the agents list; Webhooks name webhooks. Neither: the
// transcript only.
type AlertRoute struct {
	Chat     bool     `yaml:"chat,omitempty" json:"chat"`
	Webhooks []string `yaml:"webhooks,omitempty" json:"webhooks,omitempty"`
}

// None reports whether the route reaches nothing.
func (r AlertRoute) None() bool { return !r.Chat && len(r.Webhooks) == 0 }

// AlertRules are the routes of the three levels and how often a persisting
// level is repeated. A nil route is not set: it falls back to the defaults.
type AlertRules struct {
	OK      *AlertRoute `yaml:"ok,omitempty" json:"ok,omitempty"`
	Warning *AlertRoute `yaml:"warning,omitempty" json:"warning,omitempty"`
	Alert   *AlertRoute `yaml:"alert,omitempty" json:"alert,omitempty"`
	// Remind is the longest gap between reminders while a warning or alert
	// persists ("6h"); "0" turns reminders off; empty falls back to the default.
	Remind string `yaml:"remind,omitempty" json:"remind,omitempty"`
}

// Empty reports whether nothing is set.
func (r *AlertRules) Empty() bool {
	return r == nil || (r.OK == nil && r.Warning == nil && r.Alert == nil && r.Remind == "")
}

// Route returns the route set for a class (ok, warning, alert), nil if none.
func (r *AlertRules) Route(class string) *AlertRoute {
	if r == nil {
		return nil
	}
	switch class {
	case LevelOK:
		return r.OK
	case LevelWarning:
		return r.Warning
	case LevelAlert:
		return r.Alert
	}
	return nil
}

// SetRoute sets the route of a class.
func (r *AlertRules) SetRoute(class string, rt *AlertRoute) error {
	switch class {
	case LevelOK:
		r.OK = rt
	case LevelWarning:
		r.Warning = rt
	case LevelAlert:
		r.Alert = rt
	default:
		return fmt.Errorf("level %q: use %s, %s or %s", class, LevelOK, LevelWarning, LevelAlert)
	}
	return nil
}

// AlertSettings are the workspace's defaults and webhooks (State.Alerts).
type AlertSettings struct {
	Defaults AlertRules `yaml:"defaults,omitempty" json:"defaults"`
	Webhooks []Webhook  `yaml:"webhooks,omitempty" json:"webhooks,omitempty"`
}

// DefaultRemind is how often a persisting warning or alert is repeated.
const DefaultRemind = 6 * time.Hour

// Bounds of a reminder gap.
const (
	MinRemind = 10 * time.Minute
	MaxRemind = 30 * 24 * time.Hour
)

// AlertClass maps a level to the class the rules use: ok, warning or alert.
// failed counts as alert; unknown and anything unexpected as warning.
func AlertClass(level string) string {
	switch level {
	case LevelOK:
		return LevelOK
	case LevelAlert, LevelFailed:
		return LevelAlert
	}
	return LevelWarning
}

// BuiltinRoute is what a class does when neither the agent nor the settings
// say: ok is the transcript only, warning and alert go to chat and the mark.
func BuiltinRoute(class string) AlertRoute {
	if class == LevelOK {
		return AlertRoute{}
	}
	return AlertRoute{Chat: true}
}

// EffectiveRoute is the route of class for an agent: its own rule, else the
// workspace default, else the built-in one.
func EffectiveRoute(agent *AlertRules, st *AlertSettings, class string) AlertRoute {
	if r := agent.Route(class); r != nil {
		return *r
	}
	if st != nil {
		if r := st.Defaults.Route(class); r != nil {
			return *r
		}
	}
	return BuiltinRoute(class)
}

// ParseRemind reads a reminder gap: "6h", "90m", "1d", or "0" for off.
func ParseRemind(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "0" || s == "off" {
		return 0, nil
	}
	d, err := parseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("remind %q: use a duration such as 6h or 1d, or 0 for off", s)
	}
	if d < MinRemind || d > MaxRemind {
		return 0, fmt.Errorf("remind %q: between 10 minutes and 30 days, or 0 for off", s)
	}
	return d, nil
}

// parseDuration reads a Go duration or a whole number of days, without bounds.
func parseDuration(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(strings.TrimSpace(s), "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 {
			return 0, errors.New("bad duration")
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(strings.TrimSpace(s))
}

// RemindEvery is the reminder gap of an agent (0: no reminders).
func RemindEvery(agent *AlertRules, st *AlertSettings) time.Duration {
	for _, r := range []*AlertRules{agent, defaultsOf(st)} {
		if r != nil && r.Remind != "" {
			if d, err := ParseRemind(r.Remind); err == nil {
				return d
			}
		}
	}
	return DefaultRemind
}

func defaultsOf(st *AlertSettings) *AlertRules {
	if st == nil {
		return nil
	}
	return &st.Defaults
}

// Webhook finds a webhook by name.
func (a *AlertSettings) Webhook(name string) *Webhook {
	if a == nil {
		return nil
	}
	for i := range a.Webhooks {
		if a.Webhooks[i].Name == name {
			return &a.Webhooks[i]
		}
	}
	return nil
}

// Empty reports whether nothing is configured.
func (a *AlertSettings) Empty() bool {
	return a == nil || (len(a.Webhooks) == 0 && a.Defaults.Empty())
}

// MaxWebhooks and MaxWebhookRefs bound the lists.
const (
	MaxWebhooks    = 32
	MaxWebhookRefs = 8
)

// Validate checks the rules: reminder gap, and that every webhook named exists
// (known may be nil: then names are only checked for shape).
func (r *AlertRules) Validate(known *AlertSettings) error {
	if r == nil {
		return nil
	}
	if r.Remind != "" {
		if _, err := ParseRemind(r.Remind); err != nil {
			return err
		}
	}
	for _, c := range []string{LevelOK, LevelWarning, LevelAlert} {
		rt := r.Route(c)
		if rt == nil {
			continue
		}
		if len(rt.Webhooks) > MaxWebhookRefs {
			return fmt.Errorf("%s: at most %d webhooks", c, MaxWebhookRefs)
		}
		for _, w := range rt.Webhooks {
			if ValidName(w) != nil {
				return fmt.Errorf("%s: %q is not a webhook name", c, w)
			}
			if known != nil && known.Webhook(w) == nil {
				return fmt.Errorf("%s: no webhook named %s (see `agentctl alert webhook list`)", c, w)
			}
		}
	}
	return nil
}

// Validate checks the settings (names, kinds, defaults).
func (a *AlertSettings) Validate() error {
	if a == nil {
		return nil
	}
	if len(a.Webhooks) > MaxWebhooks {
		return fmt.Errorf("at most %d webhooks", MaxWebhooks)
	}
	seen := map[string]bool{}
	for _, w := range a.Webhooks {
		if err := ValidName(w.Name); err != nil {
			return fmt.Errorf("webhook name: %w", err)
		}
		if seen[w.Name] {
			return fmt.Errorf("webhook %s is listed twice", w.Name)
		}
		seen[w.Name] = true
		if !ValidWebhookKind(w.Kind) {
			return fmt.Errorf("webhook %s: kind %q is not slack, discord or generic", w.Name, w.Kind)
		}
	}
	return a.Defaults.Validate(a)
}

// AlertUsers returns the names of the agents whose own rules use a webhook,
// and whether the workspace defaults do.
func (s *State) AlertUsers(webhook string) (agents []string, defaults bool) {
	uses := func(r *AlertRules) bool {
		if r == nil {
			return false
		}
		for _, c := range []string{LevelOK, LevelWarning, LevelAlert} {
			if rt := r.Route(c); rt != nil {
				for _, w := range rt.Webhooks {
					if w == webhook {
						return true
					}
				}
			}
		}
		return false
	}
	for _, a := range s.Agents {
		if a.Managed != nil && uses(a.Managed.Alerts) {
			agents = append(agents, a.Name)
		}
	}
	if s.Alerts != nil {
		defaults = uses(&s.Alerts.Defaults)
	}
	return agents, defaults
}
