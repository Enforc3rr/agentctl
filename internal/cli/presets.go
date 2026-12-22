package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
	"github.com/Enforc3rr/agentctl/internal/images"
)

func rolePresetsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "presets",
		Short: "List the ready-made permission presets for `launch --preset`",
		Long: `Presets are role specs shipped with agentctl, such as "AWS: read everything".
'agentctl launch --preset ID' creates the role (or reuses an identical one) and
binds it with the usual plan and confirmation.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			type jp struct {
				ID          string         `json:"id"`
				Module      string         `json:"module"`
				Title       string         `json:"title"`
				Description string         `json:"description"`
				Warning     string         `json:"warning,omitempty"`
				Param       string         `json:"param,omitempty"`
				Spec        map[string]any `json:"spec"`
			}
			var js []jp
			var rows [][]string
			for _, p := range app.Presets() {
				param := p.Default
				if p.Param != "" && param == "" {
					param = "<" + p.Param + ">"
				}
				js = append(js, jp{p.ID, p.Module, p.Title, p.Description, p.Warning, p.Param, p.Spec(param)})
				need := "-"
				if p.Param != "" {
					need = p.Param
				}
				rows = append(rows, []string{p.ID, p.Module, need, p.Description, p.Title})
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), js)
			}
			table(cmd.OutOrStdout(), "PRESET\tMODULE\tNEEDS\tGRANTS\tNAME", rows)
			w := cmd.OutOrStdout()
			fmt.Fprintln(w, "\nUse: agentctl launch NAME --kind codex --runtime docker --preset aws-read-all")
			fmt.Fprintln(w, "Parameters: --preset-param repositories=api,web   --preset-param namespace=default")
			for _, p := range app.Presets() {
				if p.Warning != "" {
					fmt.Fprintf(w, "Note (%s): %s\n", p.ID, p.Warning)
				}
			}
			return nil
		},
	}
}

func imageCmd() *cobra.Command {
	c := &cobra.Command{Use: "image", Short: "Docker images for managed agents"}
	var tools []string
	b := &cobra.Command{
		Use:   "build " + strings.Join(images.Kinds(), "|"),
		Short: "Build the Docker image for claude-code or codex agents now",
		Long: `agentctl builds the image an agent needs by itself the first time the agent
starts, so you rarely need this. It builds a small image (a pinned Debian base,
git, the agent's CLI as a native binary, and the tools named with --tool) as
` + "`agentctl/<kind>:<hash>`" + `, running as a non-root user. Images are built on your
machine and never published. Needs the docker daemon and network.`,
		Example: "  agentctl image build codex\n  agentctl image build claude-code --tool gcloud",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			if g.json {
				a.ImageProgress = nil
			}
			tag, err := a.BuildImage(a.Ctx, args[0], tools, a.ImageProgress)
			if err != nil {
				return err
			}
			if g.json {
				return printJSON(cmd.OutOrStdout(), map[string]string{"image": tag})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Built %s. Launch with: agentctl launch NAME --kind %s --runtime docker\n", tag, args[0])
			return nil
		},
	}
	b.Flags().StringSliceVar(&tools, "tool", nil, "a program to include, by id (gcloud); repeat for more")
	c.AddCommand(b)
	return c
}
