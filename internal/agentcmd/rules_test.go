package agentcmd

import (
	"strings"
	"testing"

	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/modules/gcp"
)

// gcpRules is the real GCP sets (all three) with project p.
func gcpRules(t *testing.T) *Rules {
	t.Helper()
	sets, err := (&gcp.GCP{}).CommandSets(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := module.ValidateCommandSets(sets); err != nil {
		t.Fatal(err)
	}
	r := &Rules{Version: RulesVersion, CredDir: "/creds", Modules: map[string]ModuleEnv{"gcp": {
		Env: map[string]string{"X": "y"}, Files: []string{"tok"}, Vars: map[string]string{"project": "p"}}}}
	for _, s := range sets {
		r.Sets = append(r.Sets, Set{Module: "gcp", ID: s.ID, Title: s.Title, Commands: s.Commands})
	}
	return r
}

func TestCheckAllowsTheDocumentedCommands(t *testing.T) {
	r := gcpRules(t)
	ok := map[string][]string{
		"list":                      {"gcloud", "compute", "instances", "list"},
		"list full":                 {"gcloud", "compute", "instances", "list", "--project=p", "--zones=europe-west1-b,europe-west1-c", "--filter=status=RUNNING AND name~^web", "--format=json", "--limit=5", "--sort-by=~name"},
		"table":                     {"gcloud", "compute", "instances", "list", "--format=table(name,zone.basename():label=ZONE,status)"},
		"value":                     {"gcloud", "compute", "instances", "list", "--format=value(name)"},
		"space form":                {"gcloud", "compute", "instances", "list", "--limit", "5", "--zones", "us-east1-b"},
		"describe":                  {"gcloud", "compute", "instances", "describe", "web-1", "--zone=europe-west1-b", "--format=yaml"},
		"describe, positional last": {"gcloud", "compute", "instances", "describe", "--zone", "z-1", "web-1"},
		"operations":                {"gcloud", "compute", "operations", "list", "--filter=targetLink~web-2", "--limit", "5"},
		"serial":                    {"gcloud", "compute", "instances", "get-serial-port-output", "web-1", "--zone=z-1", "--port=1", "--start=0"},
		"start":                     {"gcloud", "compute", "instances", "start", "a", "b", "--zone=z-1", "--async"},
		"stop":                      {"gcloud", "compute", "instances", "stop", "a", "--zone=z-1"},
		"reset":                     {"gcloud", "compute", "instances", "reset", "a", "--zone=z-1"},
	}
	for name, argv := range ok {
		if _, err := r.Check(argv); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckPassesFlagsAsOneArgument(t *testing.T) {
	r := gcpRules(t)
	m, err := r.Check([]string{"gcloud", "compute", "instances", "describe", "--zone", "z-1", "web-1", "--format", "json"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(m.Args, " "); got != "compute instances describe --zone=z-1 --format=json web-1" {
		t.Fatal(got)
	}
}

func TestCheckRefusesEverythingElse(t *testing.T) {
	r := gcpRules(t)
	base := []string{"gcloud", "compute", "instances", "list"}
	with := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }
	bad := map[string][]string{
		"empty":                      {},
		"program path":               {"/usr/bin/gcloud", "compute", "instances", "list"},
		"program relative":           {"./gcloud", "compute", "instances", "list"},
		"program shell":              {"sh", "-c", "gcloud compute instances list"},
		"program with args in one":   {"gcloud compute instances list"},
		"unknown subcommand":         {"gcloud", "compute", "instances", "delete", "web-2"},
		"delete":                     {"gcloud", "compute", "instances", "delete", "web-2", "--zone=z"},
		"other group":                {"gcloud", "iam", "service-accounts", "list"},
		"auth":                       {"gcloud", "auth", "print-access-token"},
		"config":                     {"gcloud", "config", "list"},
		"flag before path":           {"gcloud", "--project=p", "compute", "instances", "list"},
		"path prefix only":           {"gcloud", "compute", "instances"},
		"impersonate":                with("--impersonate-service-account=x@y.iam.gserviceaccount.com"),
		"impersonate abbreviated":    with("--impersonate=x"),
		"impersonate abbreviated 2":  with("--impersonate-service-account"),
		"account":                    with("--account=a@b.c"),
		"configuration":              with("--configuration=prod"),
		"access token file":          with("--access-token-file=/etc/passwd"),
		"flags file":                 with("--flags-file=/tmp/x.yaml"),
		"log http":                   with("--log-http"),
		"billing project":            with("--billing-project=x"),
		"verbosity":                  with("--verbosity=debug"),
		"abbreviated filter":         with("--filt=x"),
		"abbreviated format":         with("--form=json"),
		"abbreviated zones":          with("--zone=z"),
		"abbreviated limit":          with("--lim=5"),
		"single dash":                with("-q"),
		"single dash filter":         with("-f", "x"),
		"double dash":                with("--"),
		"double dash then flag":      with("--", "--account=x"),
		"flag case":                  with("--LIMIT=5"),
		"repeated flag":              with("--limit=5", "--limit=6"),
		"repeated flag spaced":       with("--limit", "5", "--limit=6"),
		"missing value":              with("--limit"),
		"switch given a value":       {"gcloud", "compute", "instances", "stop", "a", "--async=true"},
		"value is a flag":            with("--limit", "--account=x"),
		"empty value":                with("--limit="),
		"leading dash positional":    {"gcloud", "compute", "instances", "describe", "-web", "--zone=z"},
		"dash positional flaglike":   {"gcloud", "compute", "instances", "describe", "--account=x", "--zone=z"},
		"missing positional":         {"gcloud", "compute", "instances", "describe", "--zone=z"},
		"too many positionals":       {"gcloud", "compute", "instances", "describe", "a", "b", "--zone=z"},
		"stray positional on list":   with("extra"),
		"project other":              with("--project=other"),
		"project empty":              with("--project="),
		"newline in value":           with("--filter=a\nb"),
		"newline in positional":      {"gcloud", "compute", "instances", "describe", "a\nb", "--zone=z"},
		"newline in program":         {"gcloud\n", "compute", "instances", "list"},
		"NUL":                        with("--filter=a\x00b"),
		"tab":                        with("--filter=a\tb"),
		"semicolon in filter":        with("--filter=a;rm -rf /"),
		"backtick in filter":         with("--filter=`id`"),
		"ampersand in filter":        with("--filter=a&b"),
		"pipe in filter":             with("--filter=a|b"),
		"backslash in filter":        with("--filter=a\\b"),
		"at in filter":               with("--filter=@/etc/passwd"),
		"braces in filter":           with("--filter={x}"),
		"leading dash filter":        with("--filter=-x"),
		"file in format":             with("--format=json > /tmp/x"),
		"format file path":           with("--format=csv[no-heading](/etc/passwd)"),
		"format config":              with("--format=config"),
		"format at file":             with("--format=@/tmp/x"),
		"format quotes":              with("--format=value('x')"),
		"format unknown fn":          with("--format=value(name.read())"),
		"format redirect":            with("--format=table(name)>/tmp/x"),
		"zone injection":             with("--zones=a;b"),
		"zone path":                  with("--zones=../x"),
		"limit negative":             with("--limit=-1"),
		"limit big":                  with("--limit=99999999"),
		"sort-by quote":              with("--sort-by='x'"),
		"serial port 5":              {"gcloud", "compute", "instances", "get-serial-port-output", "a", "--zone=z", "--port=5"},
		"serial flag from other set": {"gcloud", "compute", "instances", "get-serial-port-output", "a", "--zone=z", "--filter=x"},
		"instance name upper":        {"gcloud", "compute", "instances", "describe", "WEB", "--zone=z"},
		"instance name dollar":       {"gcloud", "compute", "instances", "describe", "$(id)", "--zone=z"},
		"instance name quote":        {"gcloud", "compute", "instances", "describe", "a'b", "--zone=z"},
		"instance name space":        {"gcloud", "compute", "instances", "describe", "a b", "--zone=z"},
		"instance name url":          {"gcloud", "compute", "instances", "describe", "http://x/y", "--zone=z"},
		"six names":                  {"gcloud", "compute", "instances", "start", "a", "b", "c", "d", "e", "f", "--zone=z"},
		"too many args":              append([]string{"gcloud", "compute", "instances", "list"}, strings.Split(strings.Repeat("--limit=1 ", 70), " ")...),
		"huge arg":                   with("--filter=" + strings.Repeat("a", 2000)),
		"invalid utf8":               with("--filter=\xff"),
	}
	for name, argv := range bad {
		_, err := r.Check(argv)
		if err == nil {
			t.Errorf("%s: accepted %q", name, argv)
			continue
		}
		var ref *Refusal
		if !asRefusal(err, &ref) || !strings.HasPrefix(err.Error(), "not an allowed command") || !strings.Contains(err.Error(), "allowed commands:") || !strings.Contains(err.Error(), "gcloud compute instances list") {
			t.Errorf("%s: the refusal does not say what is allowed: %v", name, err)
		}
	}
}

func asRefusal(err error, out **Refusal) bool {
	r, ok := err.(*Refusal)
	*out = r
	return ok
}

func TestCheckWithNoSetsRefusesAll(t *testing.T) {
	r := &Rules{Version: RulesVersion, CredDir: "/c", Modules: map[string]ModuleEnv{}}
	_, err := r.Check([]string{"gcloud", "compute", "instances", "list"})
	if err == nil || !strings.Contains(err.Error(), "no commands are allowed") {
		t.Fatal(err)
	}
}

func TestRulesValidate(t *testing.T) {
	r := gcpRules(t)
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	r.Sets[0].Commands[0].Program = "bash"
	if r.Validate() == nil {
		t.Fatal("a shell in the rules file was accepted")
	}
	r2 := gcpRules(t)
	r2.Version = 9
	if r2.Validate() == nil {
		t.Fatal("wrong version accepted")
	}
	r3 := gcpRules(t)
	r3.Modules["gcp"] = ModuleEnv{Env: map[string]string{"PATH": "/x"}}
	if r3.Validate() == nil {
		t.Fatal("reserved env in the rules file was accepted")
	}
	r4 := gcpRules(t)
	delete(r4.Modules, "gcp")
	if r4.Validate() == nil {
		t.Fatal("set without a module environment accepted")
	}
}
