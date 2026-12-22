package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/module"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// ErrImageNotBuilt is wrapped by the errors for a default agent image that is
// missing or was not built by agentctl.
var ErrImageNotBuilt = errors.New("agent image not built")

// Labels on images agentctl builds. The hash is the SHA-256 of the generated
// Dockerfile, so a retagged or older image is not trusted.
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
		return fmt.Sprintf("the image %s was not built by this version of agentctl (its labels are missing or differ), so it is not used: remove it with `docker rmi %s` and agentctl builds a new one, or pass --image to use an image you trust", e.Tag, e.Tag)
	}
	return fmt.Sprintf("the %s image %s is not built yet", e.Kind, e.Tag)
}
func (e *ImageNotBuilt) Unwrap() error { return ErrImageNotBuilt }

// ToolsFor lists the tool ids the given command sets need, sorted. A set that
// does not name one needs none. An id agentctl has no recipe for is an error
// that says what to do.
func (a *App) ToolsFor(refs []model.CommandRef) ([]string, error) {
	cache := map[string][]module.CommandSet{}
	seen := map[string]bool{}
	for _, r := range refs {
		sets, ok := cache[r.Module]
		if !ok {
			var err error
			if sets, err = a.ModuleCommandSets(r.Module); err != nil {
				return nil, err
			}
			cache[r.Module] = sets
		}
		for _, s := range sets {
			if s.ID != r.Set {
				continue
			}
			for _, t := range s.Tools {
				if !images.HasTool(t) {
					return nil, fmt.Errorf("%s %s: %w", r.Module, r.Set, &images.UnknownToolError{ID: t})
				}
				seen[t] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out, nil
}

// ImageBuild is the image agentctl would build for kind with the programs the
// command sets need.
func (a *App) ImageBuild(kind string, cmds []model.CommandRef) (*images.Build, error) {
	tools, err := a.ToolsFor(cmds)
	if err != nil {
		return nil, err
	}
	return images.Make(images.Spec{Kind: kind, Tools: tools})
}

// CheckBuild returns nil when the local image for b exists and carries
// agentctl's labels with b's Dockerfile hash, else an *ImageNotBuilt. A
// missing image is detected by `docker image inspect` failing while the
// daemon answers, not by its error text.
func (a *App) CheckBuild(b *images.Build) error {
	format := `{{index .Config.Labels "` + LabelBuiltBy + `"}} {{index .Config.Labels "` + LabelDockerfile + `"}}`
	out, ierr := exec.Command(runtime.DockerBin(), "image", "inspect", "--format", format, b.Tag).Output()
	if ierr != nil {
		if err := (runtime.Docker{Bin: runtime.DockerBin()}).Available(); err != nil {
			return err
		}
		return &ImageNotBuilt{Kind: b.Spec.Kind, Tag: b.Tag}
	}
	if strings.TrimSpace(string(out)) != "agentctl "+b.Hash {
		return &ImageNotBuilt{Kind: b.Spec.Kind, Tag: b.Tag, Untrusted: true}
	}
	return nil
}

// ImageProgress is how far an image build is: Done of Total steps, and a
// short plain label of what is happening ("installing gcloud").
type ImageProgress struct {
	Done, Total int
	Label       string
}

// Text is "installing gcloud (3 of 9)".
func (p ImageProgress) Text() string {
	if p.Total == 0 {
		return p.Label
	}
	return fmt.Sprintf("%s (%d of %d)", p.Label, p.Done, p.Total)
}

// ImageResult says what EnsureImage did.
type ImageResult struct {
	Tag     string
	Built   bool   // false: it was already there
	LogPath string // the whole build output, kept for the `l` key; "" if none
}

// BuildLogPath is where the output of the last image build is kept.
func BuildLogPath() string {
	d := downloadCacheDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "image-build.log")
}

// EnsureImage makes sure the generated image for b exists, building it when
// it does not. It can be cancelled through ctx; progress (may be nil) gets
// "N of M" and a plain label. The full build output goes to BuildLogPath.
func (a *App) EnsureImage(ctx context.Context, b *images.Build, progress func(ImageProgress)) (*ImageResult, error) {
	if progress == nil {
		progress = func(ImageProgress) {}
	}
	d := runtime.Docker{Bin: runtime.DockerBin()}
	if err := d.Available(); err != nil {
		return nil, err
	}
	err := a.CheckBuild(b)
	if err == nil {
		return &ImageResult{Tag: b.Tag}, nil
	}
	var nb *ImageNotBuilt
	if !errors.As(err, &nb) {
		return nil, err
	}
	// An untrusted image under this tag is replaced: the tag holds a hash of
	// the Dockerfile, so only a retag can make it differ.
	progress(ImageProgress{Label: "preparing"})
	dir, err := os.MkdirTemp("", "agentctl-image-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), b.Dockerfile, 0o600); err != nil {
		return nil, err
	}
	logPath := BuildLogPath()
	var logw io.Writer = io.Discard
	if logPath != "" {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err == nil {
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600); err == nil {
				defer f.Close()
				logw = f
			} else {
				logPath = ""
			}
		}
	}
	cmd := exec.CommandContext(ctx, runtime.DockerBin(), "build", "--progress=plain",
		"--label", LabelBuiltBy+"=agentctl", "--label", LabelDockerfile+"="+b.Hash, "-t", b.Tag, dir)
	cmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	var tail []string
	go func() {
		defer close(done)
		bp := newBuildParser(b.Spec)
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			l := sc.Text()
			fmt.Fprintln(logw, l)
			if tail = append(tail, l); len(tail) > 8 {
				tail = tail[1:]
			}
			if p, ok := bp.line(l); ok {
				progress(p)
			}
		}
	}()
	werr := cmd.Wait()
	_ = pw.Close()
	<-done
	if ctx.Err() != nil {
		return nil, fmt.Errorf("building the image was cancelled: %w", ctx.Err())
	}
	if werr != nil {
		return nil, fmt.Errorf("docker could not build the image: %v\n%s", werr, strings.Join(tail, "\n"))
	}
	return &ImageResult{Tag: b.Tag, Built: true, LogPath: logPath}, nil
}

var (
	vertexRe = regexp.MustCompile(`^#(\d+) \[([^\]]+?) (\d+)/(\d+)\] `)
	doneRe   = regexp.MustCompile(`^#(\d+) (DONE|CACHED)\b`)
)

// buildParser turns BuildKit's plain output into progress: a step is a
// "#N [stage i/n] ..." vertex; it counts as done on "#N DONE" or "#N CACHED".
// Total grows as vertices appear, which BuildKit does early.
type buildParser struct {
	spec   images.Spec
	labels map[string]string // vertex id -> stage name
	seen   map[string]bool
	done   map[string]bool
	last   string
}

func newBuildParser(s images.Spec) *buildParser {
	return &buildParser{spec: s, labels: map[string]string{}, seen: map[string]bool{}, done: map[string]bool{}}
}

func (b *buildParser) label(stage string) string {
	switch {
	case stage == "fetch":
		return "preparing downloads"
	case stage == "harness":
		if b.spec.Kind == "codex" {
			return "installing Codex"
		}
		return "installing Claude Code"
	case strings.HasPrefix(stage, "tool-"):
		return "installing " + strings.TrimPrefix(stage, "tool-")
	}
	return "assembling the image"
}

func (b *buildParser) line(l string) (ImageProgress, bool) {
	if m := vertexRe.FindStringSubmatch(l); m != nil {
		b.labels[m[1]] = b.label(m[2])
		b.seen[m[1]] = true
		b.last = b.labels[m[1]]
	} else if m := doneRe.FindStringSubmatch(l); m != nil {
		if !b.seen[m[1]] {
			return ImageProgress{}, false
		}
		b.done[m[1]] = true
		b.last = b.labels[m[1]]
	} else {
		return ImageProgress{}, false
	}
	return ImageProgress{Done: len(b.done), Total: len(b.seen), Label: b.last}, true
}

// BuildImage builds the default (no tools) image for kind, or the one for
// tools, printing each line docker prints. For `agentctl image build`.
func (a *App) BuildImage(ctx context.Context, kind string, tools []string, progress func(ImageProgress)) (tag string, err error) {
	b, err := images.Make(images.Spec{Kind: kind, Tools: tools})
	if err != nil {
		return "", err
	}
	if _, err := a.EnsureImage(ctx, b, progress); err != nil {
		return "", err
	}
	return b.Tag, nil
}
