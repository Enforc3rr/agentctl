package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
)

func elfFile(t *testing.T, arch string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agentctl")
	if err := os.WriteFile(p, elfBytes(arch), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// dynamicELF is elfBytes plus a PT_INTERP program header.
func dynamicELF(arch string) []byte {
	h := elfBytes(arch)
	h[32] = 64 // e_phoff
	h[56] = 1  // e_phnum
	ph := make([]byte, 56)
	ph[0] = 3 // PT_INTERP
	return append(h, ph...)
}

func elfBytes(arch string) []byte {
	h := make([]byte, 64)
	copy(h, "\x7fELF")
	h[4], h[5], h[6], h[16] = 2, 1, 1, 2
	h[18] = map[string]byte{"amd64": 0x3e, "arm64": 0xb7}[arch]
	h[20], h[52], h[54], h[58] = 1, 64, 56, 64
	return h
}

type fakeFetcher struct {
	calls int
	err   error
}

func (f *fakeFetcher) Fetch(version, arch string) (string, error) {
	f.calls++
	return "/cache/" + version + "/" + arch, f.err
}

func TestDynamicExecutableIsNotMounted(t *testing.T) {
	dyn := filepath.Join(t.TempDir(), "agentctl")
	os.WriteFile(dyn, dynamicELF("amd64"), 0o755)
	if isStatic(dyn) {
		t.Fatal("PT_INTERP not detected")
	}
	exe := func() (string, error) { return dyn, nil }
	_, _, err := BinarySelector{HostOS: "linux", HostArch: "amd64", Version: "dev", Executable: exe}.Select("amd64")
	if err == nil || !strings.Contains(err.Error(), "CGO_ENABLED=0") || !strings.Contains(err.Error(), "--agentctl-binary") {
		t.Fatalf("dev dynamic: %v", err)
	}
	f := &fakeFetcher{}
	p, src, err := BinarySelector{HostOS: "linux", HostArch: "amd64", Version: "v1.0.0", Executable: exe, Fetcher: f}.Select("amd64")
	if err != nil || src != SourceDownload || f.calls != 1 {
		t.Fatalf("release dynamic: %q %q %v", p, src, err)
	}
	// an override is the operator's choice, dynamic or not
	if _, src, err := (BinarySelector{Override: dyn, Executable: exe}).Select("amd64"); err != nil || src != SourceOverride {
		t.Fatalf("override: %v", err)
	}
}

var runtimeArch string

func TestBinarySelection(t *testing.T) {
	stat := map[string]string{"amd64": elfFile(t, "amd64"), "arm64": elfFile(t, "arm64")}
	exe := func() (string, error) { return stat[runtimeArch], nil }
	good, wrongArch := elfFile(t, "arm64"), elfFile(t, "amd64")
	notELF := filepath.Join(t.TempDir(), "x")
	os.WriteFile(notELF, []byte("#!/bin/sh\n"), 0o755)

	cases := []struct {
		name       string
		sel        BinarySelector
		arch       string
		wantPath   string
		wantSource string
		wantErr    string
		fetches    int
	}{
		{"linux same arch uses the executable", BinarySelector{HostOS: "linux", HostArch: "amd64", Version: "dev", Executable: exe}, "amd64", "@exe", SourceExecutable, "", 0},
		{"linux dev build still uses the executable", BinarySelector{HostOS: "linux", HostArch: "arm64", Executable: exe}, "arm64", "@exe", SourceExecutable, "", 0},
		{"override wins over a matching host", BinarySelector{Override: good, HostOS: "linux", HostArch: "arm64", Executable: exe}, "arm64", good, SourceOverride, "", 0},
		{"override of the wrong arch", BinarySelector{Override: wrongArch, HostOS: "linux", HostArch: "arm64", Executable: exe}, "arm64", "", "", "needs linux/arm64", 0},
		{"override that is not ELF", BinarySelector{Override: notELF}, "amd64", "", "", "not a Linux executable", 0},
		{"override that is missing", BinarySelector{Override: "/nope/agentctl"}, "amd64", "", "", "does not exist", 0},
		{"darwin release build downloads", BinarySelector{HostOS: "darwin", HostArch: "arm64", Version: "v1.2.3", Executable: exe, Fetcher: &fakeFetcher{}}, "arm64", "/cache/v1.2.3/arm64", SourceDownload, "", 1},
		{"linux arch mismatch downloads", BinarySelector{HostOS: "linux", HostArch: "amd64", Version: "1.2.3", Executable: exe, Fetcher: &fakeFetcher{}}, "arm64", "/cache/1.2.3/arm64", SourceDownload, "", 1},
		{"darwin dev build fails and names the flag", BinarySelector{HostOS: "darwin", HostArch: "arm64", Version: "dev", Executable: exe, Fetcher: &fakeFetcher{}}, "arm64", "", "", "--agentctl-binary PATH", 0},
		{"empty version is a dev build", BinarySelector{HostOS: "windows", HostArch: "amd64", Executable: exe, Fetcher: &fakeFetcher{}}, "amd64", "", "", "runtime.agentctl_binary", 0},
		{"download failure names the flag", BinarySelector{HostOS: "darwin", HostArch: "arm64", Version: "v1", Executable: exe, Fetcher: &fakeFetcher{err: errors.New("offline")}}, "arm64", "", "", "offline", 1},
		{"odd architecture", BinarySelector{HostOS: "linux", HostArch: "386", Executable: exe}, "386", "", "", "unsupported container architecture", 0},
	}
	for _, c := range cases {
		runtimeArch = c.sel.HostArch
		path, src, err := c.sel.Select(c.arch)
		if c.wantPath == "@exe" {
			c.wantPath = stat[c.sel.HostArch]
		}
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
			}
		} else if err != nil || !samePath(path, c.wantPath) || src != c.wantSource {
			t.Errorf("%s: got %q %q %v, want %q %q", c.name, path, src, err, c.wantPath, c.wantSource)
		}
		if f, ok := c.sel.Fetcher.(*fakeFetcher); ok && f.calls != c.fetches {
			t.Errorf("%s: %d fetches, want %d", c.name, f.calls, c.fetches)
		}
	}
}

func release(t *testing.T, ver, arch string, bin []byte, tamper bool) *httptest.Server {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		body []byte
	}{{"README.md", []byte("hi")}, {"agentctl", bin}} {
		tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg})
		tw.Write(f.body)
	}
	tw.Close()
	gz.Close()
	name := fmt.Sprintf("agentctl_%s_linux_%s.tar.gz", ver, arch)
	sum := sha256.Sum256(buf.Bytes())
	if tamper {
		sum[0] ^= 1
	}
	sums := fmt.Sprintf("%s  other.zip\n%s  %s\n", strings.Repeat("0", 64), hex.EncodeToString(sum[:]), name)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v" + ver + "/checksums.txt":
			w.Write([]byte(sums))
		case "/v" + ver + "/" + name:
			w.Write(buf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestGitHubFetcher(t *testing.T) {
	srv := release(t, "1.2.3", "arm64", elfBytes("arm64"), false)
	defer srv.Close()
	cache := t.TempDir()
	f := GitHubFetcher{Base: srv.URL, CacheDir: cache}
	p, err := f.Fetch("v1.2.3", "arm64")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p, cache) || CheckLinuxBinary(p, "arm64") != nil {
		t.Fatalf("fetched %s", p)
	}
	// Windows has no exec bit; the binary only runs inside a Linux container.
	if st, _ := os.Stat(p); goruntime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0 {
		t.Error("cached binary is not executable")
	}
	// the second call is served from the cache: the server is gone
	srv.Close()
	if p2, err := f.Fetch("1.2.3", "arm64"); err != nil || p2 != p {
		t.Fatalf("cache miss: %v %v", p2, err)
	}
}

func TestGitHubFetcherRefusals(t *testing.T) {
	bad := release(t, "1.0.0", "amd64", elfBytes("amd64"), true)
	defer bad.Close()
	if _, err := (GitHubFetcher{Base: bad.URL, CacheDir: t.TempDir()}).Fetch("1.0.0", "amd64"); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("tampered archive accepted: %v", err)
	}
	wrong := release(t, "1.0.0", "amd64", elfBytes("arm64"), false) // arm64 binary in an amd64 archive
	defer wrong.Close()
	cache := t.TempDir()
	if _, err := (GitHubFetcher{Base: wrong.URL, CacheDir: cache}).Fetch("1.0.0", "amd64"); err == nil || !strings.Contains(err.Error(), "linux/amd64") {
		t.Fatalf("wrong-arch binary accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "agentctl-linux", "1.0.0", "amd64", "agentctl")); err == nil {
		t.Error("a refused binary was cached")
	}
	if _, err := (GitHubFetcher{Base: bad.URL, CacheDir: t.TempDir()}).Fetch("9.9.9", "amd64"); err == nil {
		t.Error("missing release accepted")
	}
	if _, err := (GitHubFetcher{CacheDir: t.TempDir()}).Fetch("../x", "amd64"); err == nil {
		t.Error("path in version accepted")
	}
}

func TestNotELFIsNotStatic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x")
	os.WriteFile(p, []byte("not elf"), 0o755)
	if isStatic(p) || isStatic(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("an unparseable file counted as static")
	}
}

func TestCacheIsReverifiedAndTrusted(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("no unix modes")
	}
	srv := release(t, "2.0.0", "amd64", elfBytes("amd64"), false)
	defer srv.Close()
	cache := filepath.Join(t.TempDir(), "c")
	f := GitHubFetcher{Base: srv.URL, CacheDir: cache}
	p, err := f.Fetch("2.0.0", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "agentctl.sha256")); len(strings.TrimSpace(string(b))) != 64 {
		t.Fatalf("hash file: %q", b)
	}
	// Swap the cached binary for another valid ELF: the stored hash no longer
	// matches, so it is fetched again instead of mounted.
	evil := append(elfBytes("amd64"), 'x')
	os.WriteFile(p, evil, 0o755)
	if _, err := f.Fetch("2.0.0", "amd64"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); bytes.Equal(got, evil) {
		t.Fatal("a swapped cached binary was kept")
	}
	// With the server gone a tampered cache cannot be used at all.
	os.WriteFile(p, evil, 0o755)
	srv.Close()
	if _, err := f.Fetch("2.0.0", "amd64"); err == nil {
		t.Fatal("tampered cache used offline")
	}
	// A group-writable cache folder is refused.
	os.Chmod(cache, 0o775)
	if _, err := f.Fetch("2.0.0", "amd64"); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("group-writable cache: %v", err)
	}
	if _, err := (GitHubFetcher{}).Fetch("2.0.0", "amd64"); err == nil {
		t.Fatal("no cache dir accepted")
	}
}

func TestRedirectsAreRestricted(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	_, err := GitHubFetcher{Base: srv.URL, CacheDir: t.TempDir()}.Fetch("1.0.0", "amd64")
	if err == nil || !strings.Contains(err.Error(), "refusing a redirect") {
		t.Fatalf("redirect to another host: %v", err)
	}
}

// samePath compares paths after resolving links and short names (Windows
// temp dirs can appear as RUNNER~1 or runneradmin).
func samePath(a, b string) bool {
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}
