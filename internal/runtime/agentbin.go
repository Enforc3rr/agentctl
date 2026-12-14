package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"
)

// Where the agentctl binary for a container came from.
const (
	SourceOverride   = "override"   // --agentctl-binary or runtime.agentctl_binary
	SourceExecutable = "executable" // this process, mounted read-only
	SourceDownload   = "download"   // a verified release, cached
)

// Fetcher gets a Linux agentctl release binary for a version and CPU
// architecture and returns the path of a local copy.
type Fetcher interface {
	Fetch(version, goarch string) (path string, err error)
}

// BinarySelector picks the Linux agentctl binary a managed agent's container
// runs as its supervisor. Fields other than Override and Version default to the
// running process.
type BinarySelector struct {
	Override   string // explicit path (flag or config); wins
	Version    string // this build's version; "dev" or "" cannot be downloaded
	HostOS     string // default runtime.GOOS
	HostArch   string // default runtime.GOARCH
	Executable func() (string, error)
	Fetcher    Fetcher
}

// Select returns the binary path and its source for a container of arch
// (amd64 or arm64).
func (b BinarySelector) Select(arch string) (path, source string, err error) {
	if arch != "amd64" && arch != "arm64" {
		return "", "", fmt.Errorf("unsupported container architecture %q (agentctl releases cover amd64 and arm64): use --agentctl-binary PATH", arch)
	}
	hostOS, hostArch, exe := b.HostOS, b.HostArch, b.Executable
	if hostOS == "" {
		hostOS = goruntime.GOOS
	}
	if hostArch == "" {
		hostArch = goruntime.GOARCH
	}
	if exe == nil {
		exe = os.Executable
	}
	if b.Override != "" {
		if err := CheckLinuxBinary(b.Override, arch); err != nil {
			return "", "", fmt.Errorf("--agentctl-binary / runtime.agentctl_binary: %w", err)
		}
		abs, err := filepath.Abs(b.Override)
		if err != nil {
			return "", "", err
		}
		return abs, SourceOverride, nil
	}
	dynamic := ""
	if hostOS == "linux" && hostArch == arch {
		p, err := exe()
		if err != nil {
			return "", "", fmt.Errorf("cannot find the running agentctl binary: %w", err)
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		// A dynamically linked build (a plain `go build` with cgo) needs the
		// host's libc: it would crash-loop in an image without it (alpine).
		if !isStatic(p) {
			dynamic = p
		} else {
			return p, SourceExecutable, nil
		}
	}
	if b.Version == "" || b.Version == "dev" || b.Fetcher == nil {
		if dynamic != "" {
			return "", "", fmt.Errorf("this agentctl (%s) is dynamically linked, so it may not run in the container, and it is a development build with no release to download: build a static one (CGO_ENABLED=0 go build ./cmd/agentctl) and pass --agentctl-binary PATH (or set runtime.agentctl_binary)", dynamic)
		}
		return "", "", fmt.Errorf("this agentctl is a development build on %s/%s and the container is linux/%s, so there is no release to download: build a Linux binary (CGO_ENABLED=0 GOOS=linux GOARCH=%s go build ./cmd/agentctl) and pass --agentctl-binary PATH (or set runtime.agentctl_binary)", hostOS, hostArch, arch, arch)
	}
	p, err := b.Fetcher.Fetch(b.Version, arch)
	if err != nil {
		return "", "", fmt.Errorf("get agentctl %s for linux/%s: %w (or pass --agentctl-binary PATH)", b.Version, arch, err)
	}
	return p, SourceDownload, nil
}

// isStatic reports whether the ELF file has no dynamic loader (PT_INTERP). A
// file that cannot be read as ELF is not blocked here.
func isStatic(path string) bool {
	f, err := elf.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return false
		}
	}
	return true
}

// CheckLinuxBinary refuses a file that is not a Linux ELF executable for arch.
func CheckLinuxBinary(path, arch string) error {
	f, err := elf.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%s does not exist", path)
		}
		return fmt.Errorf("%s is not a Linux executable", path)
	}
	defer f.Close()
	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch]
	if f.Machine != want || f.Class != elf.ELFCLASS64 {
		return fmt.Errorf("%s is built for %s, the container needs linux/%s", path, f.Machine, arch)
	}
	return nil
}

// ---------- download ----------

// ReleaseBase is where GitHubFetcher reads releases from.
const ReleaseBase = "https://github.com/Enforc3rr/agentctl/releases/download"

const (
	maxArchive   = 200 << 20
	maxChecksums = 1 << 20
)

// GitHubFetcher downloads a release archive, checks it against the release's
// checksums.txt (as install.sh does) and caches the binary.
type GitHubFetcher struct {
	Base     string // default ReleaseBase
	CacheDir string // e.g. the user cache dir
	Client   *http.Client
}

// Fetch implements Fetcher.
func (f GitHubFetcher) Fetch(version, goarch string) (string, error) {
	ver := strings.TrimPrefix(version, "v")
	if ver == "" || strings.ContainsAny(ver, "/\\ ") || strings.Contains(ver, "..") {
		return "", fmt.Errorf("bad version %q", version)
	}
	dst := filepath.Join(f.CacheDir, "agentctl-linux", ver, goarch, "agentctl")
	if CheckLinuxBinary(dst, goarch) == nil {
		return dst, nil
	}
	base := f.Base
	if base == "" {
		base = ReleaseBase
	}
	base += "/v" + ver
	cl := f.Client
	if cl == nil {
		cl = &http.Client{Timeout: 5 * time.Minute}
	}
	archive := fmt.Sprintf("agentctl_%s_linux_%s.tar.gz", ver, goarch)
	sums, err := get(cl, base+"/checksums.txt", maxChecksums)
	if err != nil {
		return "", err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		fs := strings.Fields(line)
		if len(fs) == 2 && strings.TrimPrefix(fs[1], "*") == archive {
			want = strings.ToLower(fs[0])
		}
	}
	if want == "" {
		return "", fmt.Errorf("%s is not listed in checksums.txt", archive)
	}
	data, err := get(cl, base+"/"+archive, maxArchive)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != want {
		return "", fmt.Errorf("checksum mismatch for %s: refusing to use it", archive)
	}
	bin, err := extractAgentctl(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", archive, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return "", err
	}
	if err := CheckLinuxBinary(tmp.Name(), goarch); err != nil {
		return "", fmt.Errorf("%s: %w", archive, err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return "", err
	}
	return dst, nil
}

func get(cl *http.Client, url string, limit int64) ([]byte, error) {
	resp, err := cl.Get(url)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", url, err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("download %s: too large", url)
	}
	return b, nil
}

func extractAgentctl(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, errors.New("agentctl not found in the archive")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == "agentctl" && !strings.Contains(h.Name, "/") {
			return io.ReadAll(io.LimitReader(tr, maxArchive))
		}
	}
}
