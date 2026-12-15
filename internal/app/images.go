package app

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// ErrImageNotBuilt is wrapped by the errors for a default agent image that is
// missing or was not built by agentctl; the TUI offers to build it.
var ErrImageNotBuilt = errors.New("agent image not built")

// Labels on images `agentctl image build` makes. The hash is the SHA-256 of the
// embedded Dockerfile, so a retagged or older image is not trusted.
const (
	LabelBuiltBy    = "io.agentctl.built-by"
	LabelDockerfile = "io.agentctl.dockerfile-sha256"
)

// ImageNotBuilt is the typed form of that error. Untrusted is true when an
// image with the tag exists but lacks the labels or has a different hash.
type ImageNotBuilt struct {
	Kind, Tag string
	Untrusted bool
}

func (e *ImageNotBuilt) Error() string {
	if e.Untrusted {
		return fmt.Sprintf("the image %s was not built by this version of agentctl (its labels are missing or differ), so it is not used: rebuild it with `agentctl image build %s`, or pass --image to use an image you trust", e.Tag, e.Kind)
	}
	return fmt.Sprintf("the %s image %s is not built yet: run `agentctl image build %s` (takes a minute; needs the docker daemon and network), or pass --image", e.Kind, e.Tag, e.Kind)
}
func (e *ImageNotBuilt) Unwrap() error { return ErrImageNotBuilt }

func dockerfileHash(kind string) (string, error) {
	df, err := images.Dockerfile(kind)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(df)
	return hex.EncodeToString(sum[:]), nil
}

// CheckImage returns nil when the local image for kind (images.Tag) exists and
// carries agentctl's labels with the current Dockerfile hash, else an
// *ImageNotBuilt. A missing image is detected by `docker image inspect`
// failing while the daemon answers, not by its error text.
func (a *App) CheckImage(kind string) error {
	tag := images.Tag(kind)
	want, err := dockerfileHash(kind)
	if err != nil {
		return err
	}
	format := `{{index .Config.Labels "` + LabelBuiltBy + `"}} {{index .Config.Labels "` + LabelDockerfile + `"}}`
	out, ierr := exec.Command(runtime.DockerBin(), "image", "inspect", "--format", format, tag).Output()
	if ierr != nil {
		if err := (runtime.Docker{Bin: runtime.DockerBin()}).Available(); err != nil {
			return err
		}
		return &ImageNotBuilt{Kind: kind, Tag: tag}
	}
	if strings.TrimSpace(string(out)) != "agentctl "+want {
		return &ImageNotBuilt{Kind: kind, Tag: tag, Untrusted: true}
	}
	return nil
}

// BuildImage builds the embedded Dockerfile for kind (claude-code or codex)
// as images.Tag(kind), calling out with each line docker prints. It runs the
// docker CLI directly (no shell). The image is labelled with LabelBuiltBy and
// the Dockerfile hash (see CheckImage). There is no cancel or timeout.
func (a *App) BuildImage(kind string, out func(string)) (tag string, err error) {
	tag = images.Tag(kind)
	df, err := images.Dockerfile(kind)
	if err != nil {
		return "", err
	}
	if out == nil {
		out = func(string) {}
	}
	if err := (runtime.Docker{Bin: runtime.DockerBin()}).Available(); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "agentctl-image-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), df, 0o600); err != nil {
		return "", err
	}
	hash, err := dockerfileHash(kind)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(runtime.DockerBin(), "build", "--progress=plain", "--label", LabelBuiltBy+"=agentctl", "--label", LabelDockerfile+"="+hash, "-t", tag, dir)
	cmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return "", err
	}
	done := make(chan struct{})
	var tail []string
	go func() {
		defer close(done)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			l := sc.Text()
			out(l)
			if tail = append(tail, l); len(tail) > 8 {
				tail = tail[1:]
			}
		}
	}()
	werr := cmd.Wait()
	_ = pw.Close()
	<-done
	if werr != nil {
		return "", fmt.Errorf("docker build failed: %v\n%s", werr, strings.Join(tail, "\n"))
	}
	return tag, nil
}
