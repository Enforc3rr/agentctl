package gcp

import (
	"errors"
	"fmt"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// Command sets for managed agents without a shell (see module.Commander).
// Every flag is listed by its exact name; gcloud accepts abbreviations of
// flags, so an unlisted --impersonate is refused as well as the full name.
// Not listed, so refused: --impersonate-service-account, --account,
// --configuration, --access-token-file, --flags-file, --log-http,
// --billing-project, --verbosity and every other flag.

const (
	zoneRe     = `[a-z]([-a-z0-9]{0,61}[a-z0-9])?`
	instanceRe = `[a-z]([-a-z0-9]{0,61}[a-z0-9])?`
	// A format is a plain name, optionally with a list of keys:
	// json, value(name,zone.basename()), table(name,status:label=STATE).
	// No quotes, no slashes, no @ and no = except in :label=, so nothing in it
	// names a file: gcloud formats cannot write files, but this keeps it so.
	formatRe = `(json|yaml|text|csv|value|table|flattened|none)(\(` + formatTermRe + `(,` + formatTermRe + `)*\))?`
	keyRe    = `[A-Za-z_][A-Za-z0-9_.\[\]*]{0,80}`
	// terms: key, key.basename(), key:label=WORD, key:sort=N
	formatTermRe = keyRe + `(\.(basename|scope)\(\))?(:(label=[A-Za-z0-9_]{1,40}|sort=[0-9]{1,2}))*`
	// A filter has letters, digits and the usual operators; no backslash,
	// backtick, semicolon, pipe, ampersand, @ or braces.
	filterRe = `[A-Za-z0-9_.:=~!<>*^$()\[\]/, "'-]{1,300}`
	sortRe   = `~?[A-Za-z][A-Za-z0-9_.]{0,60}(,~?[A-Za-z][A-Za-z0-9_.]{0,60}){0,4}`
)

func pat(p string) module.ValueRule { return module.ValueRule{Kind: module.ValuePattern, Pattern: p} }

func fl(name, p string) module.Flag { return module.Flag{Name: name, Value: pat(p)} }

var (
	fProject = module.Flag{Name: "--project", Value: module.ValueRule{Kind: module.ValueVar, Var: "project"}}
	fFormat  = fl("--format", formatRe)
	fFilter  = fl("--filter", filterRe)
	fLimit   = fl("--limit", `[0-9]{1,6}`)
	fSort    = fl("--sort-by", sortRe)
	fZone    = fl("--zone", zoneRe)
	fZones   = fl("--zones", `[a-z][-a-z0-9]{0,40}(,[a-z][-a-z0-9]{0,40}){0,9}`)
)

func oneName() module.Positionals {
	return module.Positionals{Min: 1, Max: 1, Value: pat(instanceRe)}
}

func gc(path []string, args module.Positionals, flags ...module.Flag) module.Command {
	return module.Command{Program: "gcloud", Path: path, Flags: flags, Args: args}
}

func (g *GCP) CommandSets(*module.Env) ([]module.CommandSet, error) {
	inst := []string{"compute", "instances"}
	return []module.CommandSet{
		{
			ID: "read-vms", Title: "Read VM status", Default: true, Tools: []string{"gcloud"},
			Words: []string{"vm", "vms", "virtual machine", "virtual machines", "instance", "instances", "compute"},
			Commands: []module.Command{
				gc(append(append([]string{}, inst...), "list"), module.Positionals{}, fProject, fFormat, fFilter, fLimit, fSort, fZones),
				gc(append(append([]string{}, inst...), "describe"), oneName(), fProject, fFormat, fZone),
				gc([]string{"compute", "operations", "list"}, module.Positionals{}, fProject, fFormat, fFilter, fLimit, fSort, fZones),
			},
		},
		{
			ID: "read-serial-logs", Title: "Read serial console logs", Tools: []string{"gcloud"}, Warning: "can show secrets",
			Words: []string{"serial", "serial log", "serial logs", "console log", "console logs", "boot log", "boot logs"},
			Commands: []module.Command{
				gc(append(append([]string{}, inst...), "get-serial-port-output"), oneName(), fProject, fZone,
					fl("--port", `[1-4]`), fl("--start", `[0-9]{1,12}`)),
			},
		},
		{
			ID: "start-stop-vms", Title: "Start and stop VMs", Tools: []string{"gcloud"}, Warning: "changes things",
			Words: []string{"restart", "reboot", "reset", "start and stop", "start vm", "start vms", "stop vm", "stop vms"},
			Commands: []module.Command{
				gc(append(append([]string{}, inst...), "start"), module.Positionals{Min: 1, Max: 5, Value: pat(instanceRe)}, fProject, fZone, module.Flag{Name: "--async", Switch: true}),
				gc(append(append([]string{}, inst...), "stop"), module.Positionals{Min: 1, Max: 5, Value: pat(instanceRe)}, fProject, fZone, module.Flag{Name: "--async", Switch: true}),
				gc(append(append([]string{}, inst...), "reset"), module.Positionals{Min: 1, Max: 5, Value: pat(instanceRe)}, fProject, fZone, module.Flag{Name: "--async", Switch: true}),
			},
		},
	}, nil
}

// CommandEnv signs gcloud in as the agent's own service account: the token
// file agentctl writes (and refreshes) for this role, a private empty gcloud
// configuration folder, the role's project, no prompts. Nothing of the
// operator's login (gcloud configuration, application default credentials) is
// reachable: the program gets no HOME and none of those variables.
func (g *GCP) CommandEnv(env *module.Env, t module.Target) (*module.CommandEnv, error) {
	env, err := scoped(env, t.Role.Spec)
	if err != nil {
		return nil, err
	}
	_, project, _, err := target(env, t)
	if err != nil {
		return nil, err
	}
	if project == "" {
		return nil, errors.New("gcp: the role has no project, so gcloud has no project to be fixed to")
	}
	file := "gcp-gcloud-token-" + t.Role.Name
	return &module.CommandEnv{
		Env: map[string]string{
			"CLOUDSDK_AUTH_ACCESS_TOKEN_FILE":                 module.CredDirPlaceholder + "/" + file,
			"CLOUDSDK_CONFIG":                                 module.ScratchPlaceholder + "/gcloud",
			"CLOUDSDK_CORE_PROJECT":                           project,
			"CLOUDSDK_CORE_DISABLE_PROMPTS":                   "1",
			"CLOUDSDK_CORE_DISABLE_USAGE_REPORTING":           "true",
			"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK": "true",
			// On a GCE host the metadata server is a way back to the host's own identity.
			"CLOUDSDK_CORE_CHECK_GCE_METADATA": "false",
		},
		Files: []string{file},
		Vars:  map[string]string{"project": project},
		Hint:  fmt.Sprintf("A command set does not grant cloud permissions: if this is a permission error, the agent's role %s must include the IAM roles these commands need (for VMs, roles/compute.viewer to read and roles/compute.instanceAdmin.v1 to start and stop).", t.Role.Name),
	}, nil
}
