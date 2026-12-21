package agentcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func serve(t *testing.T, e *runEnv, in string) []map[string]any {
	t.Helper()
	var out bytes.Buffer
	srv := &Server{Runner: e.r}
	if err := srv.Serve(context.Background(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		res = append(res, m)
	}
	return res
}

func errCode(m map[string]any) int {
	e, ok := m["error"].(map[string]any)
	if !ok {
		return 0
	}
	return int(e["code"].(float64))
}

func TestMCPHandshakeListAndCall(t *testing.T) {
	e := newRunEnv(t, "echo VMS")
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"ping"}
{"jsonrpc":"2.0","id":3,"method":"tools/list"}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","compute","instances","list"]}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","compute","instances","delete","x"]}}}
`
	res := serve(t, e, in)
	if len(res) != 5 { // the notification gets no answer
		t.Fatalf("%d answers: %v", len(res), res)
	}
	if res[0]["result"].(map[string]any)["protocolVersion"] != "2025-03-26" {
		t.Fatalf("%v", res[0])
	}
	tools := res[2]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "run_command" || !strings.Contains(tools[0].(map[string]any)["description"].(string), "gcloud compute instances list") {
		t.Fatalf("%v", tools)
	}
	call := res[3]["result"].(map[string]any)
	if call["isError"] != false || !strings.Contains(call["content"].([]any)[0].(map[string]any)["text"].(string), "VMS") {
		t.Fatalf("%v", call)
	}
	ref := res[4]["result"].(map[string]any)
	if ref["isError"] != true || !strings.Contains(ref["content"].([]any)[0].(map[string]any)["text"].(string), "not an allowed command") {
		t.Fatalf("%v", ref)
	}
}

func TestMCPProtocolErrors(t *testing.T) {
	e := newRunEnv(t, "echo VMS")
	huge := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"run_command","arguments":{"argv":["gcloud","` + strings.Repeat("a", MaxRequest) + `"]}}}`
	cases := []struct {
		name, in string
		code     int // protocol error, or 0 for a tool error result
	}{
		{"not json", `{nope`, -32700},
		{"a batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, -32600},
		{"no version", `{"id":1,"method":"ping"}`, -32600},
		{"no method", `{"jsonrpc":"2.0","id":1}`, -32600},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, -32601},
		{"unknown tool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"bash","arguments":{"command":"id"}}}`, -32602},
		{"params not an object", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":[1]}`, -32602},
		{"too large", huge, -32600},
	}
	for _, c := range cases {
		res := serve(t, e, c.in+"\n")
		if len(res) != 1 || errCode(res[0]) != c.code {
			t.Errorf("%s: %v", c.name, res)
		}
	}
	// tool-level argument mistakes are results the model can read, and run nothing
	for name, args := range map[string]string{
		"no arguments":  `null`,
		"not an object": `"x"`,
		"extra key":     `{"argv":["gcloud"],"shell":true}`,
		"argv not list": `{"argv":"gcloud compute instances list"}`,
		"argv numbers":  `{"argv":[1,2]}`,
		"command key":   `{"command":"gcloud compute instances list"}`,
	} {
		res := serve(t, e, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_command","arguments":`+args+`}}`+"\n")
		if len(res) != 1 || res[0]["result"] == nil || res[0]["result"].(map[string]any)["isError"] != true {
			t.Errorf("%s: %v", name, res)
		}
	}
	if e.ran() {
		t.Fatal("a malformed call ran the program")
	}
	// the server keeps going after an oversized line
	res := serve(t, e, huge+"\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if len(res) != 2 || errCode(res[0]) != -32600 || res[1]["result"] == nil {
		t.Fatalf("%v", res)
	}
	// a request that ends without a newline is still read
	if res := serve(t, e, `{"jsonrpc":"2.0","id":2,"method":"ping"}`); len(res) != 1 {
		t.Fatalf("%v", res)
	}
}
