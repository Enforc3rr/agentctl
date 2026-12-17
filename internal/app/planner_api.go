package app

import "context"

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
	// or "accept_warnings" ("true"): Execute refuses while Plan.Warnings is
	// non-empty and not accepted, and any other change resets it.
	// It re-checks the plan and returns the updated one.
	Edit(field, value string) (*Plan, error)
	// Execute creates everything in the reviewed plan, in its Steps order.
	// On a failure it stops and reports what was already created.
	Execute(ctx context.Context, progress func(step string)) (*PlanResult, error)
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
	NewRoles []PlanRole // roles Execute creates
	Grants   []string   // role names given to the agent, existing and new
	Steps    []string   // human-readable steps, in order
	CLI      string     // the equivalent agentctl command(s), for reference
	Warnings []string
	Errors   []string // non-empty blocks Execute
}

// PlanAgent is the agent part of a plan.
type PlanAgent struct {
	Name, Kind, Runtime, Model string
	Instructions               string // drafted by the model, editable
	Start                      bool   // off by default
}

// PlanRole is a role the plan creates.
type PlanRole struct {
	Name, Module, Description string
	Spec                      map[string]any
	Summary                   string // "AWS prod · ReadOnlyAccess (managed policy)"
	Warnings, Errors          []string
}

// PlanResult says what Execute did.
type PlanResult struct {
	Agent   string
	Created []string // steps that completed, in order
	Failed  string   // the step that failed, "" when all passed
	Err     error
}
