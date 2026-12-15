// Package images holds the Dockerfiles of the agent images agentctl can build
// (`agentctl image build`). examples/docker/*/Dockerfile are copies for people
// who build by hand; a test keeps them identical.
package images

import (
	"bytes"
	"embed"
	"fmt"
	"sort"
)

//go:embed codex/Dockerfile claude-code/Dockerfile
var files embed.FS

// Kinds are the agent kinds that have an image.
func Kinds() []string {
	k := []string{"claude-code", "codex"}
	sort.Strings(k)
	return k
}

// Tag is the local image tag for a kind, or "" when the kind has no image.
func Tag(kind string) string {
	for _, k := range Kinds() {
		if k == kind {
			return "agentctl/" + kind + ":local"
		}
	}
	return ""
}

// Dockerfile returns the Dockerfile text for a kind.
func Dockerfile(kind string) ([]byte, error) {
	if Tag(kind) == "" {
		return nil, fmt.Errorf("no image for kind %q (have %v)", kind, Kinds())
	}
	b, err := files.ReadFile(kind + "/Dockerfile")
	if err != nil {
		return nil, err
	}
	// A Windows checkout can turn LF into CRLF (see .gitattributes). Docker
	// and the label hash must not depend on that.
	return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), nil
}
