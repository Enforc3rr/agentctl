package model

import (
	"testing"
	"time"
)

func TestAlertClass(t *testing.T) {
	for in, want := range map[string]string{"ok": "ok", "warning": "warning", "alert": "alert", "failed": "alert", "unknown": "warning", "": "warning", "weird": "warning"} {
		if got := AlertClass(in); got != want {
			t.Errorf("AlertClass(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEffectiveRoutePrecedence(t *testing.T) {
	st := &AlertSettings{Defaults: AlertRules{Alert: &AlertRoute{Chat: true, Webhooks: []string{"slack-ops"}}, Warning: &AlertRoute{}}}
	own := &AlertRules{OK: &AlertRoute{Chat: true}}
	cases := []struct {
		rules *AlertRules
		class string
		chat  bool
		hooks int
	}{
		{nil, "ok", false, 0},     // built in: ok is the transcript only
		{nil, "warning", true, 0}, // built in
		{nil, "alert", true, 0},
		{nil, "bogus", false, 0}, // an unknown class has no route at all (callers pass AlertClass)
	}
	for _, c := range cases {
		if r := EffectiveRoute(c.rules, nil, c.class); r.Chat != c.chat || len(r.Webhooks) != c.hooks {
			t.Errorf("builtin %s: %+v", c.class, r)
		}
	}
	if r := EffectiveRoute(nil, st, "alert"); !r.Chat || len(r.Webhooks) != 1 {
		t.Errorf("defaults alert: %+v", r)
	}
	if r := EffectiveRoute(nil, st, "warning"); !r.None() {
		t.Errorf("a default can switch a level off: %+v", r)
	}
	if r := EffectiveRoute(own, st, "ok"); !r.Chat {
		t.Errorf("agent rule must win: %+v", r)
	}
	if r := EffectiveRoute(own, st, "alert"); len(r.Webhooks) != 1 {
		t.Errorf("an agent without its own alert rule uses the default: %+v", r)
	}
}

func TestRemind(t *testing.T) {
	for in, want := range map[string]time.Duration{"6h": 6 * time.Hour, "90m": 90 * time.Minute, "1d": 24 * time.Hour, "0": 0, "off": 0} {
		if got, err := ParseRemind(in); err != nil || got != want {
			t.Errorf("ParseRemind(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "soon", "1m", "-2h", "100d", "xd"} {
		if _, err := ParseRemind(in); err == nil {
			t.Errorf("ParseRemind(%q) accepted", in)
		}
	}
	if got := RemindEvery(nil, nil); got != DefaultRemind {
		t.Errorf("default = %v", got)
	}
	if got := RemindEvery(&AlertRules{Remind: "2h"}, &AlertSettings{Defaults: AlertRules{Remind: "12h"}}); got != 2*time.Hour {
		t.Errorf("agent = %v", got)
	}
	if got := RemindEvery(&AlertRules{}, &AlertSettings{Defaults: AlertRules{Remind: "0"}}); got != 0 {
		t.Errorf("defaults off = %v", got)
	}
}

func TestAlertSettingsValidate(t *testing.T) {
	ok := &AlertSettings{Webhooks: []Webhook{{Name: "slack-ops", Kind: "slack"}}, Defaults: AlertRules{Alert: &AlertRoute{Chat: true, Webhooks: []string{"slack-ops"}}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]*AlertSettings{
		"bad kind":     {Webhooks: []Webhook{{Name: "w", Kind: "teams"}}},
		"bad name":     {Webhooks: []Webhook{{Name: "W X", Kind: "slack"}}},
		"duplicate":    {Webhooks: []Webhook{{Name: "w", Kind: "slack"}, {Name: "w", Kind: "slack"}}},
		"missing hook": {Defaults: AlertRules{Alert: &AlertRoute{Webhooks: []string{"nope"}}}},
		"bad remind":   {Defaults: AlertRules{Remind: "now"}},
	} {
		if s.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestReservedSecrets(t *testing.T) {
	for _, n := range []string{"provider/openai", "webhook/slack-ops"} {
		if !IsReservedSecret(n) {
			t.Errorf("%s", n)
		}
	}
	if IsReservedSecret("github-app-key") {
		t.Error("ordinary secret reserved")
	}
}
