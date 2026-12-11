package github

import "sort"

type permInfo struct {
	group  string // repository | organization | account
	levels []string
	desc   string
}

var (
	lvRW  = []string{"read", "write"}
	lvR   = []string{"read"}
	lvW   = []string{"write"}
	lvRWA = []string{"read", "write", "admin"}
)

// permLevels lists the GitHub App fine-grained permissions (as accepted by
// POST /app/installations/{id}/access_tokens) and their allowed levels.
var permLevels = map[string]permInfo{
	// Repository permissions
	"actions":                    {"repository", lvRW, "Workflows, workflow runs and artifacts"},
	"administration":             {"repository", lvRW, "Repository creation, deletion, settings, teams and collaborators"},
	"artifact_metadata":          {"repository", lvRW, "Artifact metadata records (storage and deployment records)"},
	"attestations":               {"repository", lvRW, "Artifact attestations"},
	"checks":                     {"repository", lvRW, "Checks on code"},
	"codespaces":                 {"repository", lvRW, "Create, edit, delete and list codespaces"},
	"codespaces_lifecycle_admin": {"repository", lvRW, "Manage the lifecycle of codespaces (start, stop)"},
	"codespaces_metadata":        {"repository", lvR, "Codespaces metadata such as devcontainers and machine types"},
	"codespaces_secrets":         {"repository", lvW, "Restrict codespaces user secrets to this repository"},
	"contents":                   {"repository", lvRW, "Repository contents, commits, branches, downloads, releases and merges"},
	"custom_properties":          {"repository", lvRW, "Custom property values on the repository"},
	"dependabot_secrets":         {"repository", lvRW, "Dependabot secrets"},
	"deployments":                {"repository", lvRW, "Deployments and deployment statuses"},
	"discussions":                {"repository", lvRW, "Discussions and related comments and labels"},
	"environments":               {"repository", lvRW, "Environments, environment secrets and variables"},
	"issues":                     {"repository", lvRW, "Issues and related comments, assignees, labels and milestones"},
	"merge_queues":               {"repository", lvRW, "Merge queues and their entries"},
	"metadata":                   {"repository", lvR, "Search repositories, list collaborators and access repository metadata (always granted)"},
	"packages":                   {"repository", lvRW, "Packages published to GitHub Packages"},
	"pages":                      {"repository", lvRW, "GitHub Pages builds and status"},
	"pull_requests":              {"repository", lvRW, "Pull requests and related comments, assignees, labels, milestones and merges"},
	"repository_hooks":           {"repository", lvRW, "Repository webhooks"},
	"repository_projects":        {"repository", lvRWA, "Classic projects of the repository"},
	"secret_scanning_alerts":     {"repository", lvRW, "Secret scanning alerts"},
	"secrets":                    {"repository", lvRW, "Actions secrets"},
	"security_events":            {"repository", lvRW, "Code scanning alerts and security events"},
	"single_file":                {"repository", lvRW, "Access to one file set by the App"},
	"statuses":                   {"repository", lvRW, "Commit statuses"},
	"variables":                  {"repository", lvRW, "Actions variables"},
	"vulnerability_alerts":       {"repository", lvRW, "Dependabot alerts"},
	"workflows":                  {"repository", lvW, "Update GitHub Actions workflow files"},
	"repository_advisories":      {"repository", lvRW, "Repository security advisories"},
	"code_scanning_autofixes":    {"repository", lvRW, "Code scanning autofixes"},
	"copilot_coding_agent":       {"repository", lvRW, "Assign work to the Copilot coding agent"},

	// Organization permissions
	"members":                                     {"organization", lvRW, "Organization members and teams"},
	"organization_administration":                 {"organization", lvRW, "Organization settings"},
	"organization_announcement_banners":           {"organization", lvRW, "Organization announcement banners"},
	"organization_api_insights":                   {"organization", lvR, "Organization API usage insights"},
	"organization_campaigns":                      {"organization", lvRW, "Security campaigns"},
	"organization_copilot_seat_management":        {"organization", lvW, "Copilot Business seats and settings"},
	"organization_copilot_metrics":                {"organization", lvR, "Copilot usage metrics"},
	"organization_custom_org_roles":               {"organization", lvRW, "Custom organization roles"},
	"organization_custom_properties":              {"organization", lvRWA, "Custom repository properties of the organization"},
	"organization_custom_roles":                   {"organization", lvRW, "Custom repository roles"},
	"organization_events":                         {"organization", lvR, "Organization events"},
	"organization_hooks":                          {"organization", lvRW, "Organization webhooks"},
	"organization_knowledge_bases":                {"organization", lvRW, "Copilot knowledge bases"},
	"organization_packages":                       {"organization", lvRW, "Organization packages"},
	"organization_personal_access_token_requests": {"organization", lvRW, "Requests for fine-grained PATs to the organization"},
	"organization_personal_access_tokens":         {"organization", lvRW, "Fine-grained PATs with access to the organization"},
	"organization_plan":                           {"organization", lvR, "Organization plan"},
	"organization_projects":                       {"organization", lvRWA, "Organization projects"},
	"organization_secrets":                        {"organization", lvRW, "Organization Actions secrets"},
	"organization_dependabot_secrets":             {"organization", lvRW, "Organization Dependabot secrets"},
	"organization_self_hosted_runners":            {"organization", lvRW, "Self-hosted runners and runner groups"},
	"organization_user_blocking":                  {"organization", lvRW, "Users blocked by the organization"},
	"organization_codespaces":                     {"organization", lvRW, "Organization codespaces"},
	"organization_codespaces_secrets":             {"organization", lvRW, "Organization codespaces secrets"},
	"organization_codespaces_settings":            {"organization", lvRW, "Organization codespaces settings"},
	"organization_actions_variables":              {"organization", lvRW, "Organization Actions variables"},
	"organization_private_registries":             {"organization", lvRW, "Organization private registries"},
	"team_discussions":                            {"organization", lvRW, "Team discussions"},

	// Account (user) permissions
	"email_addresses":         {"account", lvRW, "User email addresses"},
	"followers":               {"account", lvRW, "User followers"},
	"git_ssh_keys":            {"account", lvRW, "User Git SSH keys"},
	"gpg_keys":                {"account", lvRW, "User GPG keys"},
	"interaction_limits":      {"account", lvRW, "Interaction limits on repositories"},
	"profile":                 {"account", lvW, "User profile"},
	"starring":                {"account", lvRW, "Starred repositories"},
	"copilot_messages":        {"account", lvR, "Copilot Chat messages"},
	"copilot_editor_context":  {"account", lvR, "Copilot editor context"},
	"codespaces_user_secrets": {"account", lvRW, "User codespaces secrets"},
	"ssh_signing_keys":        {"account", lvRW, "User SSH signing keys"},
	"plan":                    {"account", lvR, "User plan"},
	"watching":                {"account", lvRW, "Watched repositories"},
	"gists":                   {"account", lvW, "User gists"},
	"blocking":                {"account", lvRW, "Users blocked by the user"},
	"knowledge_bases":         {"account", lvRW, "User Copilot knowledge bases"},
}

func permNames() []string {
	var out []string
	for k := range permLevels {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
