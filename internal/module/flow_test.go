package module

import (
	"os"
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/model"
)

func TestFlowAdaptersOverTheProtocol(t *testing.T) {
	e, calls := capPlugin(t, `["flow"]`, `flow) echo '{"flow":{"questions":[{"id":"q","prompt":"Q?"}],"presets":["x"]}}';;
match_roles) echo '{"matches":[{"role":"r1","reason":"same"}]}';;
build_role) echo '{"draft":{"name":"n","spec":{"a":"b"},"summary":"s"}}';;`)
	f, ok := AsFlower(e)
	if !ok {
		t.Fatal("no Flower with the capability")
	}
	fl, err := f.Flow(nil)
	if err != nil || len(fl.Questions) != 1 || fl.Questions[0].ID != "q" {
		t.Fatalf("flow %+v %v", fl, err)
	}
	m, err := f.MatchRoles(nil, map[string]string{"q": "a"}, []*model.Role{{Name: "r1"}})
	if err != nil || len(m) != 1 || m[0].Role != "r1" {
		t.Fatalf("matches %+v %v", m, err)
	}
	d, err := f.BuildRole(nil, map[string]string{"q": "a"})
	if err != nil || d.Name != "n" || Str(d.Spec, "a") != "b" {
		t.Fatalf("draft %+v %v", d, err)
	}
	if caps := Capabilities(e); len(caps) != 1 || caps[0] != CapFlow {
		t.Fatalf("caps %v", caps)
	}
	// without the capability the plugin is never asked
	e2, calls2 := capPlugin(t, `[]`, "")
	if _, ok := AsFlower(e2); ok {
		t.Fatal("Flower without the capability")
	}
	b, _ := os.ReadFile(calls2)
	if strings.Contains(string(b), "flow") {
		t.Fatalf("plugin was called: %s", b)
	}
	// an empty answer is an error, not a nil dereference
	e3, _ := capPlugin(t, `["flow"]`, "")
	f3, _ := AsFlower(e3)
	if _, err := f3.Flow(nil); err == nil {
		t.Fatal("empty flow accepted")
	}
	if _, err := f3.BuildRole(nil, nil); err == nil {
		t.Fatal("empty draft accepted")
	}
	_ = calls
}

func TestSlugAndRoleName(t *testing.T) {
	if Slug(" Prod Acct/1 ") != "prod-acct-1" || RoleName("aws", "", "Read All") != "aws-read-all" {
		t.Fatal(Slug(" Prod Acct/1 "), RoleName("aws", "", "Read All"))
	}
	if n := RoleName(strings.Repeat("a", 60)); len(n) > 40 {
		t.Fatal(n)
	}
	if !SameSet([]string{"A", "b"}, []string{"b", "a", "a"}) || SameSet([]string{"a"}, []string{"b"}) {
		t.Fatal("SameSet")
	}
}

func TestFlowPluginOutputIsCapped(t *testing.T) {
	e, _ := capPlugin(t, `["flow"]`, `flow) head -c 2000000 /dev/zero | tr '\0' 'x';;`)
	f, _ := AsFlower(e)
	if _, err := f.Flow(nil); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err %v", err)
	}
}
