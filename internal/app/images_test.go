package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/Enforc3rr/agentctl/internal/images"
	"github.com/Enforc3rr/agentctl/internal/model"
)

// scriptDocker writes a docker that runs body for each subcommand; $1 is the
// subcommand. It records every call in the file named by $CALLS.
func scriptDocker(t *testing.T, body string) (calls string) {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	calls = filepath.Join(dir, "calls")
	p := filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$@\" >> '" + calls + "'\n" + body
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENTCTL_DOCKER", p)
	return calls
}

const buildKitOut = `echo '#1 [internal] load build definition'
echo '#2 [fetch 1/2] FROM docker.io/library/debian'
echo '#3 [tool-gcloud 2/2] RUN set -eu'
echo '#4 [harness 2/2] RUN set -eu'
echo '#5 [stage-3 2/6] RUN apt-get update'
echo '#2 DONE 0.1s'
echo '#3 CACHED'
echo '#4 DONE 4s'
echo '#5 DONE 9s'
`

func TestCheckBuildTrustsOnlyLabelledImages(t *testing.T) {
	a := newApp(t)
	b, _ := images.Make(images.Spec{Kind: "codex"})
	scriptDocker(t, "case \"$1\" in version) echo 27;; image) echo 'agentctl "+b.Hash+"';; *) exit 1;; esac\n")
	if err := a.CheckBuild(b); err != nil {
		t.Fatalf("labelled image: %v", err)
	}
	for _, out := range []string{"echo ' '", "echo 'agentctl deadbeef'", "echo 'other " + b.Hash + "'"} {
		scriptDocker(t, "case \"$1\" in version) echo 27;; image) "+out+";; *) exit 1;; esac\n")
		var nb *ImageNotBuilt
		if err := a.CheckBuild(b); !errors.As(err, &nb) || !nb.Untrusted {
			t.Fatalf("%s: %v", out, err)
		}
	}
	// missing: inspect fails with a message that matches no known text
	scriptDocker(t, "case \"$1\" in version) echo 27;; image) echo 'lokalisiert: Fehler' >&2; exit 1;; *) exit 1;; esac\n")
	var nb *ImageNotBuilt
	if err := a.CheckBuild(b); !errors.As(err, &nb) || nb.Untrusted || !errors.Is(err, ErrImageNotBuilt) {
		t.Fatalf("missing: %v", err)
	}
	if strings.Contains(nb.Error(), "agentctl image build") {
		t.Fatal("the message must not tell the user to build")
	}
}

func TestEnsureImageBuildsOnceWithProgress(t *testing.T) {
	a := newApp(t)
	calls := scriptDocker(t, "case \"$1\" in version) echo 27;; image) exit 1;; build) "+buildKitOut+";; *) exit 1;; esac\n")
	b, _ := images.Make(images.Spec{Kind: "claude-code", Tools: []string{"gcloud"}})
	var got []ImageProgress
	res, err := a.EnsureImage(context.Background(), b, func(p ImageProgress) { got = append(got, p) })
	if err != nil || !res.Built || res.Tag != b.Tag {
		t.Fatalf("%+v %v", res, err)
	}
	last := got[len(got)-1]
	if last.Total != 4 || last.Done != 4 {
		t.Fatalf("last progress %+v", last)
	}
	labels := ""
	for _, p := range got {
		labels += p.Label + ";"
	}
	for _, want := range []string{"installing gcloud", "installing Claude Code", "assembling the image", "preparing downloads"} {
		if !strings.Contains(labels, want) {
			t.Errorf("no %q in %s", want, labels)
		}
	}
	if !strings.Contains(last.Text(), "of 4") {
		t.Fatal(last.Text())
	}
	log, _ := os.ReadFile(res.LogPath)
	if !strings.Contains(string(log), "#4 DONE") {
		t.Fatalf("full log not kept: %q", log)
	}
	c, _ := os.ReadFile(calls)
	if !strings.Contains(string(c), "build --progress=plain --label "+LabelBuiltBy+"=agentctl --label "+LabelDockerfile+"="+b.Hash+" -t "+b.Tag) {
		t.Fatalf("build args: %s", c)
	}
}

func TestEnsureImageSkipsABuiltImage(t *testing.T) {
	a := newApp(t)
	b, _ := images.Make(images.Spec{Kind: "codex"})
	calls := scriptDocker(t, "case \"$1\" in version) echo 27;; image) echo 'agentctl "+b.Hash+"';; *) exit 1;; esac\n")
	res, err := a.EnsureImage(context.Background(), b, nil)
	if err != nil || res.Built {
		t.Fatalf("%+v %v", res, err)
	}
	if c, _ := os.ReadFile(calls); strings.Contains(string(c), "build") {
		t.Fatal("built an image that was there")
	}
}

func TestEnsureImageFailureAndCancel(t *testing.T) {
	a := newApp(t)
	b, _ := images.Make(images.Spec{Kind: "codex"})
	scriptDocker(t, "case \"$1\" in version) echo 27;; image) exit 1;; build) echo '#4 ERROR: curl: (6) Could not resolve host'; exit 1;; esac\n")
	if _, err := a.EnsureImage(context.Background(), b, nil); err == nil || !strings.Contains(err.Error(), "Could not resolve host") {
		t.Fatalf("failure: %v", err)
	}
	// cancelled: a build that never ends is stopped
	scriptDocker(t, "case \"$1\" in version) echo 27;; image) exit 1;; build) echo '#2 [fetch 1/2] FROM x'; exec sleep 30;; esac\n")
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{}, 1)
	errc := make(chan error, 1)
	go func() {
		_, err := a.EnsureImage(ctx, b, func(p ImageProgress) {
			if p.Total == 1 {
				select {
				case started <- struct{}{}:
				default:
				}
			}
		})
		errc <- err
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("build did not start")
	}
	cancel()
	select {
	case err := <-errc:
		if err == nil || !strings.Contains(err.Error(), "cancelled") {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancel did not stop the build")
	}
}

func TestManagedImageFollowsCommandsAndKeepsCustom(t *testing.T) {
	a := newApp(t)
	// custom images are never replaced
	if img, b, err := a.ManagedImage("claude-code", "my/img:1", nil); err != nil || img != "my/img:1" || b != nil {
		t.Fatalf("custom: %s %v %v", img, b, err)
	}
	// the older :local tag becomes a generated one
	img, b, err := a.ManagedImage("claude-code", "agentctl/claude-code:local", nil)
	if err != nil || b == nil || img == "agentctl/claude-code:local" || !images.IsManagedTag("claude-code", img) {
		t.Fatalf("legacy: %s %v", img, err)
	}
	// byok has the workspace image
	if img, _, err := a.ManagedImage(model.KindBYOK, "", nil); err != nil || img != "alpine:3" {
		t.Fatalf("byok: %s %v", img, err)
	}
	// unknown tool id in a plugin set: a clear message, no build
	if _, err := a.ToolsFor([]model.CommandRef{{Module: "nope", Set: "x"}}); err == nil {
		t.Fatal("unknown module")
	}
}

func TestToolsForGCPSets(t *testing.T) {
	a := newApp(t)
	tools, err := a.ToolsFor([]model.CommandRef{{Module: "gcp", Set: "read-vms"}, {Module: "gcp", Set: "start-stop-vms"}})
	if err != nil || len(tools) != 1 || tools[0] != "gcloud" {
		t.Fatalf("%v %v", tools, err)
	}
	b, err := a.ImageBuild("codex", []model.CommandRef{{Module: "gcp", Set: "read-vms"}})
	if err != nil || !strings.Contains(string(b.Dockerfile), "tool-gcloud") {
		t.Fatalf("%v", err)
	}
}
