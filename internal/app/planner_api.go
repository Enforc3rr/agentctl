package app

import (
	"context"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/model"
)

// The deploy planner behind the AI panel on the agents screen (plans 0038,
// 0039). The user describes what they want ("deploy an agent with AWS
// access that reads everything"); the planner works out what it can from the
// words, asks the rest as questions (each module defines its own, the model
// may add a few), matches existing roles or proposes new ones, and returns a
// Plan for review. Nothing is created before Execute. Requests that are not
// "deploy a new agent" (give a role, remove a role, set up a module) are
// handed to the general assistant (AssistSession) and come back as Delegate.
//
// This file is the contract between the engine (#38) and the TUI panel
// (#39). Change it only in both PRs.

// Planner is one conversation in the AI panel.
type Planner interface {
	// Ask sends free text: the first request, or a typed answer to the
	// current question, or a follow-up ("make it read-only").
	Ask(ctx context.Context, text string) (*PlanTurn, error)
	// Answer picks an option (or the "other" text) for a question.
	Answer(ctx context.Context, questionID, value string) (*PlanTurn, error)
	// Edit changes one field of the plan under review: "name",
	// "instructions", "kind", "runtime", "model", "start" ("true"/"false"),
	// "schedule" ("every 10 minutes", "10m", "08:00", "off"), "session"
	// ("fresh" or "same"), "commands" ("module:set,module:set" or "none"),
	// or "accept_warnings" ("true"): Execute refuses while Plan.Warnings is
	// non-empty and not accepted, and any other change resets it.
	// It re-checks the plan and returns the updated one.
	Edit(field, value string) (*Plan, error)
	// Execute creates everything in the reviewed plan, in its Steps order:
	// the settings entries, then the setup steps (Plan.Setup), then roles and
	// the agent. On a failure it stops and reports what was already created.
	// Called again after a failure it carries on: setup steps that finished
	// are not repeated. progress hears of every step as it starts and ends.
	Execute(ctx context.Context, progress func(PlanProgress)) (*PlanResult, error)
	// Preview is the exact system prompt and context sent to the model, for
	// the "what is sent" view (as in AssistSession.Preview).
	Preview(ctx context.Context) (system, user string)
	// Plan is the current plan, or nil before one is ready.
	Plan() *Plan
}

// PlanTurn is what the panel shows after each Ask or Answer.
type PlanTurn struct {
	Message  string        // the model's short reply, plain text
	Question *PlanQuestion // the next question, nil when there is none
	Plan     *Plan         // set when the plan is ready for review
	Delegate *AssistTurn   // set for requests handled by the general assistant
	Session  *AssistSession
}

// PlanQuestion is one thing the planner needs from the user.
type PlanQuestion struct {
	ID         string // stable, e.g. "aws.account", "agent.kind"
	Module     string // "" for agent-level questions
	Step       int    // 1-based position within Module's questions
	Steps      int    // how many questions Module has in this plan
	Prompt     string // "Which account?"
	Kind       string // "choice", "multi" or "text"
	Options    []PlanOption
	AllowOther bool     // choice/multi: may type a value not listed
	Default    string   // option value pre-selected
	Hint       string   // one line under the question
	Extra      bool     // asked by the model, not defined by the module
	Provider   string   // the sign-in question: the provider whose key or token it is for
	Stored     []string // the sign-in question: options whose credential is already stored (nothing to ask for)
	Next       []string // prompts of the questions still to come, when known (the "Next: ..." line)
}

// PlanOption is one choice of a question.
type PlanOption struct {
	Value   string
	Label   string
	Hint    string // faint text after the label: "configured", "new"
	Warning string // shown in warn colour when this option is focused
}

// Plan is the reviewed result. Nothing in it exists until Execute.
type Plan struct {
	Agent    PlanAgent
	NewRoles []PlanRole       // roles Execute creates
	Grants   []string         // role names given to the agent, existing and new
	Steps    []string         // human-readable steps, in order (setup steps included)
	Setup    []SetupStep      // what agentctl sets up itself before creating anything
	SignIn   *PlanSignIn      // how a Docker agent signs in and who pays, nil if not applicable
	Accounts []PlanAccount    // the account each module's roles are made in
	Commands []PlanCommandSet // the command sets the agent may run, with the exact commands
	Alerts   *PlanAlerts      // where a scheduled agent's alerts go; nil without a schedule
	Notes    []string         // plain sentences shown once in the review
	CLI      string           // the equivalent agentctl command(s), for reference
	Warnings []string
	Errors   []string // non-empty blocks Execute
}

// PlanSignIn says which stored credential a Docker agent signs in with and who
// pays for it. Change lists the other ways, for Edit("signin", ...).
type PlanSignIn struct {
	Method string   // "subscription" or "apikey"
	Text   string   // "your Claude subscription (counts against your plan)"
	Change []string // methods Edit("signin", m) accepts; empty when it is fixed
}

// SetupStep is something the plan sets up itself, so the review never shows
// an error for it. Step is its index in Plan.Steps.
type SetupStep struct {
	ID     string // "docker", "image" or "listener"
	Step   int
	Title  string // the same text as Steps[Step]
	Detail string // plain words under it: "first time only, about 1.2 GB"
}

// Setup step ids.
const (
	SetupDocker   = "docker"
	SetupImage    = "image"
	SetupListener = "listener"
	SetupReach    = "reach" // a container reaches agentctl serve (a firewall may stop it)
)

// StepState is where one step of Execute is.
type StepState int

const (
	StepRunning StepState = iota
	StepDone
	StepFailed
)

// PlanProgress is what Execute reports for each step: its index in
// Plan.Steps, its text, its state, and for an image build "N of M" and a
// plain label. Elapsed is the time the step has run.
type PlanProgress struct {
	Index       int
	Step        string
	State       StepState
	Done, Total int    // sub-progress of the step, 0 when it has none
	Label       string // what it is doing now: "installing gcloud"
	Elapsed     time.Duration
}

// SetupIssue is why a setup step stopped, with what the user can do.
type SetupIssue struct {
	StepID string
	// Docker is set when Docker is not usable: the state and the fix.
	Docker *DockerIssue
	// Confirm is set when the step needs a yes first (opening a port to the
	// network); answer with Edit("accept_listener", "true") and Execute again.
	Confirm string
	// BuildLog is the file with the whole setup output, "" if none.
	BuildLog string
	// Plain is one sentence for people when the raw error is build output.
	Plain string
	// Restart is set when another agentctl serve process has to be restarted
	// before the agent can connect: one sentence on how. Run Execute again to
	// check that the new address answers.
	Restart string
	// Fix is set when the step failed for something one command fixes (an
	// expired sign-in): the module worded it. Run it (App.FixCommand), then
	// Execute again.
	Fix *FixIssue
}

// DockerIssue says which of the three Docker problems it is.
type DockerIssue struct {
	State  DockerState
	Detail string
	Fix    DockerFix
}

// PlanAgent is the agent part of a plan.
type PlanAgent struct {
	Name, Kind, Runtime, Model string
	Instructions               string // drafted by the model, editable
	Start                      bool   // off by default; on when the request asks for ongoing work

	// Filled from the request (plan 0052). Schedule is nil for an agent that
	// runs on demand. Access is "" (the default) or "read" when the agent only
	// needs run_command; AccessText says so in plain words.
	Schedule      *model.Schedule
	ScheduleText  string // "every 5 min"
	ScheduleWords string // "every 5 minutes, all day, every day": what the review shows
	SessionText   string // "fresh session each run, with the last result"
	FirstRun      string // when the first run happens
	Access        string
	AccessText    string
	Commands      []model.CommandRef
	Alerts        *model.AlertRules // this agent's own rules; nil means the defaults
}

// PlanCommandSet is a command set the agent may run, as the module words it.
type PlanCommandSet struct {
	Module, Label, ID, Title, Warning string
	Commands                          []string // the exact commands
}

// PlanAlertRow is where one level goes: "chat + webhook slack-ops".
type PlanAlertRow struct{ Level, Text string }

// PlanAlerts is the alert routes in force for the new agent.
type PlanAlerts struct {
	Rows   []PlanAlertRow
	Source string   // "your defaults from Settings"
	Notes  []string // what to do when a webhook the request asked for does not exist
}

// PlanRole is a role the plan creates.
type PlanRole struct {
	Name, Module, Description string
	Spec                      map[string]any
	Summary                   string // "AWS prod · ReadOnlyAccess (managed policy)"
	Warnings, Errors          []string
	// Deferred: the check against the cloud runs right after the account is connected.
	Deferred bool
}

// PlanResult says what Execute did.
type PlanResult struct {
	Agent   string
	Created []string // steps that completed, in order
	Failed  string   // the step that failed, "" when all passed
	Err     error
	Issue   *SetupIssue // set when a setup step stopped and the user can act
	Notes   []string    // things to tell the user afterwards (serve must be restarted)
	// Review is set when a check that waited for the account found something:
	// the plan again, as it now stands, to be reviewed (and accepted) again.
	// Notice says why, in plain words.
	Review *Plan
	Notice string

	// Partial says what a step that then stopped had already written, which
	// is not a finished step (control.listen saved but serve not restarted).
	Partial []string

	dockerStep string // title of the Docker step: it changes nothing
}

// Left says in one honest sentence what a stopped Execute left behind. Getting
// Docker ready changes nothing; everything else (the image, the port setting,
// config entries, roles) stays, and a retry carries on after it.
func (r *PlanResult) Left() string {
	var kept []string
	for _, c := range r.Created {
		if c == r.dockerStep {
			continue
		}
		kept = append(kept, c)
	}
	extra := ""
	if len(r.Partial) > 0 {
		extra = " " + strings.Join(r.Partial, " ")
	}
	if len(kept) == 0 && extra == "" {
		return "Nothing was created. Your plan is kept."
	}
	if len(kept) == 0 {
		return "Your plan is kept." + extra + " Trying again carries on from here."
	}
	return "Already done and kept: " + strings.Join(kept, "; ") + "." + extra + " Your plan is kept; trying again carries on from here."
}
