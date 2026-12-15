package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/module"
)

func roleCmd() *cobra.Command {
	c := &cobra.Command{Use: "role", Aliases: []string{"roles"}, Short: "Reusable permission bundles that can be bound to any agent"}
	c.AddCommand(roleListCmd(), roleCreateCmd(), roleShowCmd(), roleUpdateCmd(), roleAddCmd(), roleRemoveCmd(), roleDeleteCmd(), roleDesignCmd(), rolePresetsCmd())
	return c
}

func roleListCmd() *cobra.Command {
	var mod string
	return withModuleFlag(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List roles",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			var rows [][]string
			type jr struct {
				Name        string         `json:"name"`
				Module      string         `json:"module"`
				Description string         `json:"description,omitempty"`
				Agents      []string       `json:"agents"`
				Spec        map[string]any `json:"spec"`
			}
			var js []jr
			for _, r := range st.Roles {
				if mod != "" && r.Module != mod {
					continue
				}
				var agents []string
				for _, b := range st.BindingsForRole(r.ID) {
					if ag := st.AgentByID(b.AgentID); ag != nil {
						agents = append(agents, ag.Name)
					}
				}
				js = append(js, jr{r.Name, r.Module, r.Description, agents, r.Spec})
				an := strings.Join(agents, ",")
				if an == "" {
					an = "-"
				}
				rows = append(rows, []string{r.Name, r.Module, an, r.Description})
			}
			if g.json {
				if js == nil {
					js = []jr{}
				}
				return printJSON(cmd.OutOrStdout(), js)
			}
			if len(rows) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No roles yet. Create one with `agentctl role create <name> --module aws ...`.")
				return nil
			}
			table(cmd.OutOrStdout(), "NAME\tMODULE\tAGENTS\tDESCRIPTION", rows)
			return nil
		},
	}, &mod)
}

func withModuleFlag(c *cobra.Command, mod *string) *cobra.Command {
	c.Flags().StringVarP(mod, "module", "m", "", "only this module")
	return c
}

// checkRolePermissions rejects a spec that names permissions missing from the
// module's catalogue. If the catalogue cannot be read it only warns.
// checkTimeout bounds the catalogue load: a slow or unreachable cloud only
// skips the check, it never holds up saving a role.
var checkTimeout = 20 * time.Second

func checkRolePermissions(cmd *cobra.Command, a *app.App, mod string, old, spec map[string]any) error {
	type result struct {
		unknown []app.UnknownPermission
		err     error
	}
	done := make(chan result, 1)
	go func() {
		u, err := a.CheckNewPermissions(mod, old, spec)
		done <- result{u, err}
	}()
	var unknown []app.UnknownPermission
	var err error
	select {
	case r := <-done:
		unknown, err = r.unknown, r.err
	case <-time.After(checkTimeout):
		err = fmt.Errorf("timed out after %s", checkTimeout)
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not check permissions against the %s catalogue: %v\n", mod, err)
		return nil
	}
	if len(unknown) == 0 {
		return nil
	}
	var lines []string
	for _, u := range unknown {
		lines = append(lines, u.Describe())
	}
	return fmt.Errorf("%s\nuse --no-check to save anyway", strings.Join(lines, "\n"))
}

func roleCreateCmd() *cobra.Command {
	var mod, desc, specFile string
	var noCheck bool
	var sets []string
	c := &cobra.Command{
		Use:   "create NAME --module MODULE",
		Short: "Create a role from a spec file or --set pairs",
		Long: `Create a reusable role. The spec keys depend on the module; see
` + "`agentctl module info <module>`" + ` and the searchable list of grantable
permissions with ` + "`agentctl catalog <module> [query]`" + `.`,
		Example: `  agentctl role create s3-reader -m aws --set account=prod --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'
  agentctl role create bq-writer -m gcp --set project=my-proj --set 'roles=[roles/bigquery.dataEditor]'
  agentctl role create repo-ci -m github --spec-file repo-ci.yaml
  agentctl role create pod-reader -m kubernetes --set namespace=default --set cluster_role=view`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if mod == "" {
				return fmt.Errorf("--module is required")
			}
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			spec, err := readSpec(specFile, sets)
			if err != nil {
				return err
			}
			if !noCheck {
				if err := checkRolePermissions(cmd, a, mod, nil, spec); err != nil {
					return err
				}
			}
			r, err := a.CreateRole(args[0], mod, desc, spec)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), r)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created %s role %s. Bind it with `agentctl bind <agent> %s`.\n", r.Module, r.Name, r.Name)
			return nil
		},
	}
	c.Flags().StringVarP(&mod, "module", "m", "", "module: aws, gcp, github, kubernetes or a plugin")
	c.Flags().StringVar(&desc, "description", "", "what the role is for")
	c.Flags().StringVarP(&specFile, "spec-file", "f", "", "YAML or JSON spec file (- for stdin)")
	c.Flags().StringArrayVar(&sets, "set", nil, "spec key=value; values parse as YAML (repeatable)")
	c.Flags().BoolVar(&noCheck, "no-check", false, "do not check permission names against the module's catalogue")
	return c
}

func roleUpdateCmd() *cobra.Command {
	var desc, specFile string
	var noCheck bool
	var sets, unsets []string
	c := &cobra.Command{
		Use:   "update NAME",
		Short: "Replace a role's spec (then run `agentctl sync` to apply it to bound agents)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			r, err := st.Role(args[0])
			if err != nil {
				return err
			}
			old, _ := deepCopy(r.Spec).(map[string]any) // --unset edits nested maps in place
			spec := r.Spec
			if specFile != "" {
				if spec, err = readSpec(specFile, nil); err != nil {
					return err
				}
			}
			if spec == nil {
				spec = map[string]any{}
			}
			// Each --set changes one key in place, so --set permissions.x=y
			// keeps the other permissions.
			if err := applySets(spec, sets); err != nil {
				return err
			}
			spec = app.NormalizeSpec(spec).(map[string]any)
			for _, k := range unsets {
				if !unsetPath(spec, strings.Split(k, ".")) {
					return fmt.Errorf("--unset %s: the role's spec has no such key", k)
				}
			}
			if !noCheck {
				if err := checkRolePermissions(cmd, a, r.Module, old, spec); err != nil {
					return err
				}
			}
			if err := a.UpdateRole(args[0], desc, spec); errors.Is(err, app.ErrNoChange) {
				fmt.Fprintf(cmd.OutOrStdout(), "%s already has that: nothing changed.\n", r.Name)
				return nil
			} else if err != nil {
				return err
			}
			n := len(st.BindingsForRole(r.ID))
			fmt.Fprintf(cmd.OutOrStdout(), "Updated role %s.", r.Name)
			if n > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), " %d agent(s) are bound: run `agentctl sync` to apply the new spec to them.", n)
			}
			fmt.Fprintln(cmd.OutOrStdout())
			return nil
		},
	}
	c.Flags().StringVar(&desc, "description", "", "new description")
	c.Flags().StringVarP(&specFile, "spec-file", "f", "", "replace the whole spec from this file")
	c.Flags().StringArrayVar(&sets, "set", nil, "change one key=value (repeatable)")
	c.Flags().StringArrayVar(&unsets, "unset", nil, "remove a key, e.g. --unset permissions or --unset permissions.issues (repeatable)")
	c.Flags().BoolVar(&noCheck, "no-check", false, "do not check permission names against the module's catalogue")
	return c
}

// unsetPath deletes a dotted key from a spec; false if it isn't there.
func unsetPath(m map[string]any, path []string) bool {
	if len(path) == 1 {
		if _, ok := m[path[0]]; !ok {
			return false
		}
		delete(m, path[0])
		return true
	}
	next, ok := m[path[0]].(map[string]any)
	return ok && unsetPath(next, path[1:])
}

func roleAddCmd() *cobra.Command {
	var noCheck bool
	c := &cobra.Command{
		Use:   "add ROLE PERMISSION...",
		Short: "Add permissions to a role without rewriting its spec",
		Long: `Add single permissions to a role: AWS actions (s3:GetObject) and managed policy
ARNs, GCP roles, GitHub permissions as name:level (contents:write replaces
contents:read), or a Kubernetes cluster_role. New names are checked against the
module's catalogue like role create. Then run ` + "`agentctl sync`" + ` to apply the change
to bound agents. Plugin modules do not support this: use role update.`,
		Example: `  agentctl role add s3-reader s3:GetObject s3:ListBucket
  agentctl role add ci contents:write`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if !noCheck {
				if err := checkAddedPermissions(cmd, a, args[0], args[1:]); err != nil {
					return err
				}
			}
			spec, n, err := a.EditRolePermissions(args[0], args[1:], nil)
			if errors.Is(err, app.ErrNoChange) {
				fmt.Fprintf(cmd.OutOrStdout(), "%s already has that: nothing changed.\n", args[0])
				return nil
			}
			if err != nil {
				return err
			}
			return printRoleEdit(cmd, "Added %d permission(s) to %s.", len(args)-1, args[0], spec, n)
		},
	}
	c.Flags().BoolVar(&noCheck, "no-check", false, "do not check permission names against the module's catalogue")
	return c
}

// checkAddedPermissions runs the catalogue check on the ids a role add would
// add. Modules that cannot be edited are left to EditRolePermissions to refuse.
func checkAddedPermissions(cmd *cobra.Command, a *app.App, roleName string, ids []string) error {
	st, err := a.Load()
	if err != nil {
		return err
	}
	r, err := st.Role(roleName)
	if err != nil {
		return err
	}
	m, err := a.Module(r.Module)
	if err != nil {
		return err
	}
	ed, ok := module.AsPermissionEditor(m)
	if !ok {
		return nil
	}
	next, err := ed.AddPermissions(r.Spec, ids)
	if err != nil {
		return err
	}
	return checkRolePermissions(cmd, a, r.Module, r.Spec, next)
}

func roleRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "remove ROLE PERMISSION...",
		Aliases: []string{"rm"},
		Short:   "Remove permissions from a role (then run `agentctl sync`)",
		Long: `Remove single permissions from a role. A permission the role does not have is an
error. GitHub permissions can be given as name or name:level.`,
		Example: `  agentctl role remove s3-reader s3:ListBucket`,
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			spec, n, err := a.EditRolePermissions(args[0], nil, args[1:])
			if err != nil {
				return err
			}
			return printRoleEdit(cmd, "Removed %d permission(s) from %s.", len(args)-1, args[0], spec, n)
		},
	}
}

func printRoleEdit(cmd *cobra.Command, format string, count int, role string, spec map[string]any, bound int) error {
	if g.json {
		return printJSON(cmd.OutOrStdout(), spec)
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, format, count, role)
	if bound > 0 {
		fmt.Fprintf(w, " %d agent(s) are bound: run `agentctl sync` to apply.", bound)
	}
	fmt.Fprintln(w)
	return nil
}

func roleShowCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show NAME",
		Short: "Show a role's spec and the agents bound to it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			st, err := a.Load()
			if err != nil {
				return err
			}
			r, err := st.Role(args[0])
			if err != nil {
				return err
			}
			agents, shown := []string{}, []string{}
			type binding struct {
				Agent      string     `json:"agent"`
				ExpiresAt  *time.Time `json:"expires_at,omitempty"`
				Expired    bool       `json:"expired"`
				Incomplete bool       `json:"incomplete,omitempty"`
			}
			bindings := []binding{}
			now := time.Now()
			for _, b := range st.BindingsForRole(r.ID) {
				if ag := st.AgentByID(b.AgentID); ag != nil {
					var notes []string
					if exp := b.ExpiryText(now); exp != "" {
						notes = append(notes, exp)
					}
					if b.Incomplete {
						notes = append(notes, "incomplete: run `agentctl bind "+ag.Name+" "+r.Name+"` again")
					}
					agents = append(agents, ag.Name)
					if len(notes) > 0 {
						shown = append(shown, ag.Name+" ("+strings.Join(notes, "; ")+")")
					} else {
						shown = append(shown, ag.Name)
					}
					bindings = append(bindings, binding{ag.Name, b.ExpiresAt, b.Expired(now), b.Incomplete})
				}
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]any{"role": r, "agents": agents, "bindings": bindings})
			}
			w := cmd.OutOrStdout()
			fmt.Fprintf(w, "Role     %s (%s)\nModule   %s\nCreated  %s by %s\n", r.Name, r.ID, r.Module, r.CreatedAt.Format("2006-01-02 15:04"), r.CreatedBy)
			if r.Description != "" {
				fmt.Fprintf(w, "About    %s\n", r.Description)
			}
			if len(agents) == 0 {
				fmt.Fprintln(w, "Agents   -")
			} else {
				fmt.Fprintf(w, "Agents   %s\n", strings.Join(shown, ", "))
			}
			out := marshalYAML(r.Spec)
			fmt.Fprintf(w, "Spec:\n%s", indent(string(out), "  "))
			return nil
		},
	}
}

func indent(s, pre string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = pre + l
	}
	return strings.Join(lines, "\n") + "\n"
}

func roleDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete a role that no agent is bound to",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if err := a.DeleteRole(args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted role %s.\n", args[0])
			return nil
		},
	}
}

// ---------- bind / unbind ----------

func bindCmd() *cobra.Command {
	var dry, permanent bool
	var adopt, forStr, until string
	c := &cobra.Command{
		Use:   "bind AGENT ROLE",
		Short: "Give an agent a role: shows the plan, then creates the cloud resources",
		Long: `Shows what will change in the cloud, asks for confirmation, then applies it.
Binding again syncs the agent with the role's current spec.
--adopt reuses resources kept from a deleted agent (see agentctl orphan list).
--for or --until time-boxes the binding (at most 90 days): credentials stop at
expiry and ` + "`agentctl expire`" + ` removes the binding. Binding again with --for or
--until renews it, --permanent removes the expiry; without them an existing
expiry is left as it is, and an expired binding must be renewed explicitly.`,
		Example: `  agentctl bind reviewer s3-reader
  agentctl bind reviewer s3-reader --dry-run
  agentctl bind reviewer s3-reader --for 4h
  agentctl bind reviewer s3-reader --until 2026-12-31T18:00:00Z
  agentctl bind new-agent s3-reader --adopt or_1a2b3c4d`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			expires, err := parseExpiry(forStr, until, time.Now())
			if err != nil {
				return err
			}
			if permanent {
				if expires != nil {
					return errors.New("use --permanent or --for/--until, not both")
				}
				expires = &time.Time{} // zero time: clear any expiry
			}
			plan, err := a.PlanBind(args[0], args[1], adopt)
			if err != nil {
				return err
			}
			if dry {
				if g.json {
					return printJSON(cmd.OutOrStdout(), plan)
				}
				printChanges(cmd.OutOrStdout(), fmt.Sprintf("Plan: bind %s to %s", args[0], args[1]), plan)
				return nil
			}
			if !g.json {
				printChanges(cmd.ErrOrStderr(), fmt.Sprintf("Plan: bind %s to %s", args[0], args[1]), plan)
			}
			if hasRealChanges(plan) {
				ok, err := confirm(cmd, "Apply these changes?")
				if err != nil || !ok {
					return orAbort(err)
				}
			}
			applied, err := a.BindExpiring(args[0], args[1], adopt, expires)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), applied)
			}
			if expires != nil && !expires.IsZero() {
				fmt.Fprintf(cmd.OutOrStdout(), "Bound %s to %s until %s.\n", args[0], args[1], expires.Format(time.RFC3339))
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Bound %s to %s.\n", args[0], args[1])
			return nil
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "only show the plan")
	c.Flags().BoolVar(&permanent, "permanent", false, "remove the binding's expiry")
	c.Flags().StringVar(&adopt, "adopt", "", "orphan id to reuse")
	c.Flags().StringVar(&forStr, "for", "", "expire the binding after this long (4h, 30m, 2d; max 90d)")
	c.Flags().StringVar(&until, "until", "", "expire the binding at this time (RFC3339)")
	return c
}

func unbindCmd() *cobra.Command {
	var keep, del bool
	c := &cobra.Command{
		Use:   "unbind AGENT ROLE",
		Short: "Take a role away from an agent",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if keep && del {
				return fmt.Errorf("pick one of --keep-resources and --delete-resources")
			}
			mode := app.ModeDelete
			if keep {
				mode = app.ModeKeep
			}
			if !keep {
				plan, err := a.PlanUnbind(args[0], args[1])
				if err != nil {
					return err
				}
				printChanges(cmd.ErrOrStderr(), fmt.Sprintf("Plan: unbind %s from %s", args[1], args[0]), plan)
				if del && hasRealChanges(plan) {
					ok, err := confirm(cmd, "Delete these cloud resources?")
					if err != nil || !ok {
						return orAbort(err)
					}
				}
				if !del && hasRealChanges(plan) {
					if g.yes {
						return fmt.Errorf("pass --delete-resources or --keep-resources with --yes")
					}
					choice, err := choose(cmd, "What should happen to the cloud resources made for this binding?", []string{
						"delete: remove them from the cloud",
						"keep:   keep them as an orphan a new agent can adopt",
						"cancel",
					})
					if err != nil {
						return err
					}
					switch choiceKey(choice) {
					case "keep":
						mode = app.ModeKeep
					case "cancel":
						return fmt.Errorf("aborted")
					}
				}
			}
			if err := a.Unbind(args[0], args[1], mode); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Unbound %s from %s (resources: %s).\n", args[1], args[0], mode)
			return nil
		},
	}
	c.Flags().BoolVar(&keep, "keep-resources", false, "keep cloud resources as an orphan")
	c.Flags().BoolVar(&del, "delete-resources", false, "delete cloud resources")
	return c
}

// deepCopy copies nested maps and lists so edits to one copy don't show in
// the other.
func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = deepCopy(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = deepCopy(e)
		}
		return out
	}
	return v
}
