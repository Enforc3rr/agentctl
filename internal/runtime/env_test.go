package runtime

import (
	goruntime "runtime"
	"strings"
	"testing"
)

func TestAgentBaseEnv(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "LC_ALL=C", "https_proxy=x", "AGENTCTL_IDENTITY=AGE-SECRET", "AWS_SECRET_ACCESS_KEY=s", "GITHUB_TOKEN=t", "KUBECONFIG=k", "path=bad", "noequals"}
	got := strings.Join(AgentBaseEnv(in), " ")
	for _, w := range []string{"PATH=/bin", "HOME=/h", "LC_ALL=C", "https_proxy=x"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %s in %q", w, got)
		}
	}
	for _, bad := range []string{"AGENTCTL", "AWS_", "GITHUB", "KUBECONFIG", "path=bad", "noequals"} {
		if bad == "path=bad" && goruntime.GOOS == "windows" {
			continue // env names are case-insensitive there, so path is PATH
		}
		if strings.Contains(got, bad) {
			t.Errorf("leaked %s in %q", bad, got)
		}
	}
}
