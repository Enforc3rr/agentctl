// Command agentctl-module-hello is a minimal agentctl plugin written in Go.
//
// Build it as an executable named agentctl-module-hello and put it on PATH or
// in <workspace>/modules/:
//
//	go build -o modules/agentctl-module-hello ./examples/modules/go-plugin
//
// It defines its own copies of the protocol types so it has no dependency on
// agentctl. The protocol: agentctl runs `agentctl-module-hello <method>` with a
// JSON request on stdin and reads one JSON response from stdout.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type request struct {
	Protocol int            `json:"protocol"`
	Method   string         `json:"method"`
	Config   map[string]any `json:"config"`
	Spec     map[string]any `json:"spec"`
	Query    string         `json:"query"`
	DryRun   bool           `json:"dry_run"`
	Target   *struct {
		Agent struct{ ID, Name string } `json:"agent"`
		Role  struct {
			ID, Name string
			Spec     map[string]any `json:"spec"`
		} `json:"role"`
		State map[string]string `json:"state"`
	} `json:"target"`
}

type permission struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
}

type change struct {
	Op       string `json:"op"`
	Resource string `json:"resource"`
	Detail   string `json:"detail,omitempty"`
}

type response struct {
	Error       string            `json:"error,omitempty"`
	Info        map[string]any    `json:"info,omitempty"`
	Permissions []permission      `json:"permissions,omitempty"`
	Changes     []change          `json:"changes,omitempty"`
	State       map[string]string `json:"state,omitempty"`
	Credentials map[string]any    `json:"credentials,omitempty"`
	Effective   []string          `json:"effective,omitempty"`
	Detail      string            `json:"detail,omitempty"`
	IDs         []string          `json:"ids,omitempty"`
}

var catalog = []permission{
	{ID: "hello:greet", Kind: "scope", Title: "Say hello"},
	{ID: "hello:wave", Kind: "scope", Title: "Wave"},
}

func handle(req request) (response, error) {
	switch req.Method {
	case "info":
		return response{Info: map[string]any{"name": "hello", "description": "Minimal Go example plugin",
			"capabilities": []string{"check", "permissions"},
			"role_spec":    []map[string]any{{"name": "scope", "type": "string", "required": true, "description": "one of hello:greet, hello:wave"}}}}, nil
	case "validate":
		if s, _ := req.Spec["scope"].(string); !strings.HasPrefix(s, "hello:") {
			return response{}, fmt.Errorf("spec.scope must be hello:greet or hello:wave")
		}
		return response{}, nil
	case "catalog":
		return response{Permissions: catalog}, nil // agentctl filters by query too
	case "check":
		// A real plugin would make a cheap authenticated read here.
		return response{Detail: "hello service reachable"}, nil
	case "permissions":
		// The permission ids in a spec, so agentctl can check them against the catalogue.
		if s, _ := req.Spec["scope"].(string); s != "" {
			return response{IDs: []string{s}}, nil
		}
		return response{}, nil
	}
	if req.Target == nil {
		return response{}, fmt.Errorf("method %q needs a target", req.Method)
	}
	t := req.Target
	switch req.Method {
	case "bind":
		// Reuse what an earlier bind (or an adopted orphan) created.
		id, op := t.State["id"], "noop"
		if id == "" {
			id, op = "hello-"+t.Agent.Name, "create"
		}
		return response{Changes: []change{{Op: op, Resource: "greeting " + id}}, State: map[string]string{"id": id}}, nil
	case "unbind":
		return response{Changes: []change{{Op: "delete", Resource: "greeting " + t.State["id"]}}}, nil
	case "credentials":
		return response{Credentials: map[string]any{"env": map[string]string{"HELLO_ID": t.State["id"]}}}, nil
	case "effective":
		return response{Effective: []string{fmt.Sprint(t.Role.Spec["scope"])}}, nil
	}
	return response{}, fmt.Errorf("unknown method %q", req.Method)
}

func main() {
	var req request
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		req.Method = ""
	}
	if req.Method == "" && len(os.Args) > 1 {
		req.Method = os.Args[1]
	}
	resp, err := handle(req)
	if err != nil {
		resp = response{Error: err.Error()}
	}
	_ = json.NewEncoder(os.Stdout).Encode(resp)
}
