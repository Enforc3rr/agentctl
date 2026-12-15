package app

import (
	"bufio"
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

// ErrImageNotBuilt is wrapped by the error for a default agent image that has
// not been built yet; the TUI offers to build it.
var ErrImageNotBuilt = errors.New("agent image not built")

// ImageNotBuilt is the typed form of that error.
type ImageNotBuilt struct{ Kind, Tag string }

func (e *ImageNotBuilt) Error() string {
	return fmt.Sprintf("the %s image %s is not built yet: run `agentctl image build %s` (takes a minute; needs the docker daemon and network)", e.Kind, e.Tag, e.Kind)
}
func (e *ImageNotBuilt) Unwrap() error { return ErrImageNotBuilt }

// ImageExists reports whether the local docker daemon has the image.
func (a *App) ImageExists(tag string) (bool, error) {
	cmd := exec.Command(runtime.DockerBin(), "image", "inspect", "--format", "{{.Id}}", tag)
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		if strings.Contains(strings.ToLower(errb.String()), "no such") {
			return false, nil
		}
		return false, fmt.Errorf("docker image inspect %s: %v: %s", tag, err, strings.TrimSpace(errb.String()))
	}
	return true, nil
}

// BuildImage builds the embedded Dockerfile for kind (claude-code or codex)
// as images.Tag(kind), calling out with each line docker prints. It runs the
// docker CLI directly (no shell). Cancel by closing stop (optional).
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
	cmd := exec.Command(runtime.DockerBin(), "build", "--progress=plain", "-t", tag, dir)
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
