package module

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// A module flow describes, as data, how the AI panel (and `agentctl assist`)
// sets up access for this module: which questions to ask, which existing
// roles satisfy the answers and how to build a new role from them. The engine
// (internal/app/planner*.go) never switches on a module name: everything it
// knows about a module comes from here. A module without a flow gets one
// question per RoleSpec field (see docs/writing-a-module.md).

// Question kinds of a FlowQuestion.
const (
	QuestionChoice = "choice"
	QuestionMulti  = "multi"
	QuestionText   = "text"
)

// FlowOption is one static choice of a question.
type FlowOption struct {
	Value   string `json:"value"`
	Label   string `json:"label,omitempty"`
	Hint    string `json:"hint,omitempty"`
	Warning string `json:"warning,omitempty"` // shown when the option is focused
	// Words are words or phrases of the user's request that point at this
	// option ("vm", "virtual machine"). The host picks the option for a
	// question when exactly one option's words are in the request, and lists
	// the matching options first otherwise. Optional: an older module sets none.
	Words []string `json:"words,omitempty"`
}

// FlowQuestion is one thing a module needs to know.
type FlowQuestion struct {
	// ID is local to the module ("account"); the engine prefixes the module
	// name ("aws.account"). Answers handed to MatchRoles and BuildRole are
	// keyed by this local ID.
	ID       string `json:"id"`
	Prompt   string `json:"prompt"`
	Kind     string `json:"kind"` // choice (default), multi or text
	Required bool   `json:"required,omitempty"`
	// DependsOn names an earlier question of this flow: this one is asked only
	// when that answer has a value (and, when DependsValue is set, is that
	// value).
	DependsOn    string `json:"depends_on,omitempty"`
	DependsValue string `json:"depends_value,omitempty"`
	// Options is a static list. OptionsField names a role spec field whose
	// choices come from FieldOptions (the AWS account picker, with its
	// consent rules); built-in modules only. Both may be set: static options
	// come first.
	Options      []FlowOption `json:"options,omitempty"`
	OptionsField string       `json:"options_field,omitempty"`
	// AllowOther lets the user type a value that is not listed.
	AllowOther bool   `json:"allow_other,omitempty"`
	Default    string `json:"default,omitempty"`
	Hint       string `json:"hint,omitempty"`
	// FromAccount fills the answer with what the chosen account manages (its
	// Target), so the question is not asked when the account decides it.
	FromAccount bool `json:"from_account,omitempty"`
}

// Flow is a module's list of questions plus the presets (ids from
// agentctl role presets) that make sense for it.
type Flow struct {
	Questions []FlowQuestion `json:"questions"`
	Presets   []string       `json:"presets,omitempty"`
	// Example is one sentence a user might type to the assistant about this
	// module ("Check the health of my VMs every 5 minutes"). {account} stands
	// for the selected account or project. Optional.
	Example string `json:"example,omitempty"`
}

// RoleMatch says an existing role satisfies the answers.
type RoleMatch struct {
	Role   string `json:"role"`
	Reason string `json:"reason,omitempty"` // "only one bucket"
}

// RoleDraft is a new role proposed from the answers. It is only a proposal:
// the engine runs the role designer's review on Spec before anything is
// created.
type RoleDraft struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Spec        map[string]any `json:"spec"`
	Summary     string         `json:"summary,omitempty"` // one line: "AWS prod · ReadOnlyAccess"
}

// Flower is an optional interface: a module that implements it describes its
// flow. A plugin takes part by declaring the "flow" capability (use AsFlower).
type Flower interface {
	// Flow lists the questions. It must not call a cloud or read secrets.
	Flow(env *Env) (Flow, error)
	// MatchRoles picks, from the existing roles of this module, the ones that
	// satisfy the answers, best first. answers is keyed by local question ID;
	// a multi answer is comma-separated.
	MatchRoles(env *Env, answers map[string]string, roles []*model.Role) ([]RoleMatch, error)
	// BuildRole proposes a new role from the answers.
	BuildRole(env *Env, answers map[string]string) (*RoleDraft, error)
}

// AsFlower returns m's Flower, or false.
func AsFlower(m Module) (Flower, bool) {
	if e, ok := m.(*External); ok {
		if !e.HasCapability(CapFlow) {
			return nil, false
		}
		return extFlower{e}, true
	}
	f, ok := m.(Flower)
	return f, ok
}

type extFlower struct{ e *External }

// noSecrets is env without its secret reader: flow methods are given the
// config but never a secret.
func noSecrets(env *Env) (*Env, context.CancelFunc) {
	c := Env{Ctx: context.Background()}
	if env != nil {
		c = *env
	}
	c.Secret = nil
	if c.Ctx == nil {
		c.Ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(c.Ctx, flowTimeout)
	c.Ctx = ctx
	return &c, cancel
}

// Flow calls of a plugin get 30 seconds and 1 MB of output: they only
// describe questions and roles.
const (
	flowTimeout   = 30 * time.Second
	flowMaxOutput = 1 << 20
)

func (x extFlower) call(req Request, env *Env) (*Response, error) {
	e, cancel := noSecrets(env)
	defer cancel()
	req.maxOut = flowMaxOutput
	return x.e.call(e, req)
}

func (x extFlower) Flow(env *Env) (Flow, error) {
	resp, err := x.call(Request{Method: "flow"}, env)
	if err != nil {
		return Flow{}, err
	}
	if resp.Flow == nil {
		return Flow{}, fmt.Errorf("module %s returned no flow", x.e.name)
	}
	return *resp.Flow, nil
}

func (x extFlower) MatchRoles(env *Env, answers map[string]string, roles []*model.Role) ([]RoleMatch, error) {
	resp, err := x.call(Request{Method: "match_roles", Answers: answers, Roles: roles}, env)
	if err != nil {
		return nil, err
	}
	return resp.Matches, nil
}

func (x extFlower) BuildRole(env *Env, answers map[string]string) (*RoleDraft, error) {
	resp, err := x.call(Request{Method: "build_role", Answers: answers}, env)
	if err != nil {
		return nil, err
	}
	if resp.Draft == nil {
		return nil, fmt.Errorf("module %s returned no role", x.e.name)
	}
	return resp.Draft, nil
}

// AnswerSet is a helper for flows: the values of a comma-separated answer.
func AnswerSet(answers map[string]string, id string) []string {
	return StrList(map[string]any{id: answers[id]}, id)
}

// Slug lowercases s into letters, digits and single dashes, for role names.
func Slug(s string) string {
	var b []byte
	dash := true
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b = append(b, byte(r))
			dash = false
		} else if !dash {
			b = append(b, '-')
			dash = true
		}
	}
	return strings.Trim(string(b), "-")
}

// SameSet reports whether a and b hold the same strings, ignoring order,
// repeats and case.
func SameSet(a, b []string) bool {
	set := func(l []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range l {
			m[strings.ToLower(strings.TrimSpace(x))] = true
		}
		return m
	}
	x, y := set(a), set(b)
	if len(x) != len(y) {
		return false
	}
	for k := range x {
		if !y[k] {
			return false
		}
	}
	return true
}

// RoleName joins parts into a valid role name (letters, digits, dashes, at
// most 40 characters), skipping empty parts.
func RoleName(parts ...string) string {
	var p []string
	for _, x := range parts {
		if x = Slug(x); x != "" {
			p = append(p, x)
		}
	}
	return ShortName(40, p...)
}
