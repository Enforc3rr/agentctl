// Package images makes the Dockerfiles of the agent images agentctl builds on
// the user's machine. A Dockerfile is generated from a harness (claude-code or
// codex) and a list of tool ids (gcloud, ...), so an image holds only what the
// agent's allowed commands need. The image tag carries a hash of the
// Dockerfile text. Nothing here is published: Claude Code's licence does not
// allow redistributing it, so every image is built locally.
package images

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Kinds are the agent kinds that have an image.
func Kinds() []string { return []string{"claude-code", "codex"} }

// Base is the pinned base image (debian bookworm slim, multi-arch index).
const Base = "debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c"

// harness is how a kind's CLI gets into the image: the npm platform package
// holds the native binary, so no Node is needed at run time.
type harness struct {
	version string
	// per architecture (Docker's TARGETARCH): npm package name and SHA-512 of
	// its tarball (the npm "integrity" value, in hex).
	arch map[string]pkg
}

type pkg struct{ name, scope, sha512 string }

var harnesses = map[string]harness{
	"claude-code": {version: "2.1.347", arch: map[string]pkg{
		"amd64": {"claude-code-linux-x64", "@anthropic-ai", "d77652855330a16b626d8bd3fa0977c040d38b0905a35b1562d5d158d2a2ae0c6482dc5adbdf0ad32711d8bdb4d2acb7486429698babe3e0fb57616a00a7e649"},
		"arm64": {"claude-code-linux-arm64", "@anthropic-ai", "c38df2dc670736077438119f8398d91f222a96f12aae20af43b932e30888ec7e8d02b6b793279d0898aa0368870f987835290c871a2a9059eece53996f38253b"},
	}},
	"codex": {version: "0.177.4", arch: map[string]pkg{
		"amd64": {"codex-0.177.4-linux-x64", "@openai/codex", "0d1bc20aa46de24ac3013cb17046151c79e20ac846912943380c995e9d003ded72f45dd91650e734a6529c656d41550f86347f879b7819e4fc8c2a7f9149df17"},
		"arm64": {"codex-0.177.4-linux-arm64", "@openai/codex", "be39e4a4f7b466c4118094a29f782343ba719305f08cd2a5e890959dad5a013bab7a5cfbe9ece4b511af8e191963e4fc18afdb1ac8c588181502d397b759ccd5"},
	}},
}

// Tool is a program agentctl knows how to put in an image. A module names a
// tool by id; the install recipe is agentctl's own, never a module's.
type Tool struct {
	ID    string
	Label string // plain words for progress: "installing gcloud"
}

var tools = []Tool{{ID: "gcloud", Label: "gcloud"}}

// Tools lists the known tool ids.
func Tools() []Tool { return append([]Tool(nil), tools...) }

var toolIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// ValidToolID is whether id has the shape of a tool id (not whether it has a
// recipe).
func ValidToolID(id string) bool { return toolIDRe.MatchString(id) }

// HasTool is whether agentctl has a recipe for id.
func HasTool(id string) bool {
	for _, t := range tools {
		if t.ID == id {
			return true
		}
	}
	return false
}

// UnknownToolError says an id has no recipe.
type UnknownToolError struct{ ID string }

func (e *UnknownToolError) Error() string {
	return fmt.Sprintf("agentctl does not know how to install %q into an agent image (it knows: %s): use --image with an image that has it", e.ID, knownTools())
}

func knownTools() string {
	var n []string
	for _, t := range tools {
		n = append(n, t.ID)
	}
	return strings.Join(n, ", ")
}

// Spec is what an image holds.
type Spec struct {
	Kind  string
	Tools []string
}

// Normalize sorts and de-duplicates the tools and checks every one has a recipe.
func (s Spec) Normalize() (Spec, error) {
	if _, ok := harnesses[s.Kind]; !ok {
		return s, fmt.Errorf("no image for kind %q (have %s)", s.Kind, strings.Join(Kinds(), ", "))
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range s.Tools {
		if !HasTool(t) {
			return s, &UnknownToolError{ID: t}
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return Spec{Kind: s.Kind, Tools: out}, nil
}

// Build is a generated image: the Dockerfile, its hash and the tag.
type Build struct {
	Spec       Spec
	Dockerfile []byte
	Hash       string // SHA-256 of Dockerfile, hex
	Tag        string // agentctl/<kind>:<first 12 hex of Hash>
}

// Make generates the Dockerfile for spec.
func Make(spec Spec) (*Build, error) {
	spec, err := spec.Normalize()
	if err != nil {
		return nil, err
	}
	df := []byte(dockerfile(spec))
	sum := sha256.Sum256(df)
	h := hex.EncodeToString(sum[:])
	return &Build{Spec: spec, Dockerfile: df, Hash: h, Tag: "agentctl/" + spec.Kind + ":" + h[:12]}, nil
}

// LegacyTag is the tag older versions built (a fixed Dockerfile, no tools).
// Images with it are no longer trusted; agents that name it are moved to a
// generated image when they start.
func LegacyTag(kind string) string {
	if _, ok := harnesses[kind]; !ok {
		return ""
	}
	return "agentctl/" + kind + ":local"
}

var generatedTagRe = regexp.MustCompile(`^[0-9a-f]{12}$`)

// IsManagedTag is whether image is one agentctl makes for kind: the legacy
// :local tag or a generated one. A custom image is never one.
func IsManagedTag(kind, image string) bool {
	if _, ok := harnesses[kind]; !ok {
		return false
	}
	pre := "agentctl/" + kind + ":"
	if !strings.HasPrefix(image, pre) {
		return false
	}
	t := image[len(pre):]
	return t == "local" || generatedTagRe.MatchString(t)
}

func dockerfile(s Spec) string {
	h := harnesses[s.Kind]
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	w("# Generated by agentctl for a %s agent", s.Kind)
	if len(s.Tools) > 0 {
		w(" with %s", strings.Join(s.Tools, ", "))
	}
	w(".\n# Built on your machine only: Claude Code's licence does not allow publishing an image.\n")
	w("# agentctl mounts its own binary and starts it as the container's command, so\n# this image holds only the agent's CLI, git, the tools named below and a non-root user.\n")
	w("# The base image is pinned by digest, and every download is pinned by version and checked by hash.\n\n")
	// Downloads happen in a throwaway stage so the image has no curl.
	w("FROM %s AS fetch\n", Base)
	w("RUN apt-get update \\\n    && apt-get install -y --no-install-recommends curl ca-certificates \\\n    && rm -rf /var/lib/apt/lists/*\n\n")
	for _, t := range s.Tools {
		w("%s\n\n", toolFetch(t))
	}
	w("%s\n", harnessFetch(s.Kind, h))
	w("FROM %s\n", Base)
	// Same first layers for every image, then tools (sorted), then the harness:
	// two agents with the same tools share everything but the harness.
	w("RUN apt-get update \\\n    && apt-get install -y --no-install-recommends git curl jq procps ca-certificates \\\n    && rm -rf /var/lib/apt/lists/* \\\n    && useradd --create-home --uid 1000 --shell /bin/bash node\n")
	for _, t := range s.Tools {
		w("%s\n", toolInstall(t))
	}
	w("%s\n", harnessInstall(s.Kind))
	w("# On Linux agentctl runs the container as your own uid anyway; this is the\n# default for Docker Desktop.\nUSER node\nWORKDIR /home/node\n")
	return b.String()
}

func harnessFetch(kind string, h harness) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FROM fetch AS harness\nARG TARGETARCH\nRUN set -eu; \\\n")
	fmt.Fprintf(&b, "    case \"$TARGETARCH\" in \\\n")
	for _, a := range []string{"amd64", "arm64"} {
		p := h.arch[a]
		fmt.Fprintf(&b, "      %s) pkg=%s; sum=%s ;; \\\n", a, p.name, p.sha512)
	}
	fmt.Fprintf(&b, "      *) echo \"unsupported architecture $TARGETARCH\" >&2; exit 1 ;; \\\n    esac; \\\n")
	if kind == "claude-code" {
		fmt.Fprintf(&b, "    curl -fsSL -o /tmp/p.tgz \"https://registry.npmjs.org/@anthropic-ai/$pkg/-/$pkg-%s.tgz\"; \\\n", h.version)
		fmt.Fprintf(&b, "    echo \"$sum  /tmp/p.tgz\" | sha512sum -c -; \\\n")
		fmt.Fprintf(&b, "    mkdir /out; tar -xzf /tmp/p.tgz -C /out --strip-components=1 package/claude\n")
		return b.String()
	}
	// codex: the tarball is /package/vendor/<triple>/{bin,codex-path,codex-resources};
	// keep the CLI, its ripgrep and bwrap, drop the voice libraries.
	fmt.Fprintf(&b, "    curl -fsSL -o /tmp/p.tgz \"https://registry.npmjs.org/@openai/codex/-/$pkg.tgz\"; \\\n")
	fmt.Fprintf(&b, "    echo \"$sum  /tmp/p.tgz\" | sha512sum -c -; \\\n")
	fmt.Fprintf(&b, "    mkdir /out; tar -xzf /tmp/p.tgz -C /out --strip-components=3 --wildcards \\\n")
	fmt.Fprintf(&b, "      'package/vendor/*/bin/codex' 'package/vendor/*/codex-path/rg' 'package/vendor/*/codex-resources/bwrap'\n")
	return b.String()
}

func harnessInstall(kind string) string {
	if kind == "claude-code" {
		return "COPY --from=harness /out/claude /usr/local/bin/claude"
	}
	return "COPY --from=harness /out /opt/codex\nRUN ln -s /opt/codex/bin/codex /usr/local/bin/codex\nENV PATH=/opt/codex/codex-path:$PATH"
}

const gcloudVersion = "596.0.1"

func toolFetch(id string) string {
	switch id {
	case "gcloud":
		return `FROM fetch AS tool-gcloud
ARG TARGETARCH
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) f=x86_64; sum=75a98e5fd27078170a9ad33ff87a630d1248595cacf91b464a9c341b2213de61 ;; \
      arm64) f=arm; sum=e0fff126166fb79a68c069db7603c8614a934160ca2077330f822359b8323b00 ;; \
      *) echo "unsupported architecture $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/g.tgz "https://dl.google.com/dl/cloudsdk/channels/rapid/downloads/google-cloud-cli-` + gcloudVersion + `-linux-$f.tar.gz"; \
    echo "$sum  /tmp/g.tgz" | sha256sum -c -; \
    tar -xzf /tmp/g.tgz -C /opt; \
    cd /opt/google-cloud-sdk; \
    rm -rf platform/bundledpythonunix platform/gsutil platform/bq bin/gsutil bin/bq .install/.backup`
	}
	return ""
}

func toolInstall(id string) string {
	switch id {
	case "gcloud":
		return `RUN apt-get update \
    && apt-get install -y --no-install-recommends python3 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=tool-gcloud /opt/google-cloud-sdk /opt/google-cloud-sdk
ENV PATH=/opt/google-cloud-sdk/bin:$PATH CLOUDSDK_PYTHON=/usr/bin/python3 CLOUDSDK_CORE_DISABLE_USAGE_REPORTING=true CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=true`
	}
	return ""
}
