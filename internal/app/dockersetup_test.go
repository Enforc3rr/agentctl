package app

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckDockerThreeStates(t *testing.T) {
	t.Setenv("AGENTCTL_DOCKER", filepath.Join(t.TempDir(), "no-such-docker"))
	if s := CheckDocker(context.Background()); s.State != DockerNoBinary {
		t.Fatalf("missing: %+v", s)
	}
	scriptDocker(t, "echo 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?' >&2; exit 1\n")
	if s := CheckDocker(context.Background()); s.State != DockerStopped || !strings.Contains(s.Detail, "Cannot connect") {
		t.Fatalf("stopped: %+v", s)
	}
	scriptDocker(t, "echo 'permission denied while trying to connect to the Docker daemon socket' >&2; exit 1\n")
	if s := CheckDocker(context.Background()); s.State != DockerDenied {
		t.Fatalf("denied: %+v", s)
	}
	scriptDocker(t, "echo 27\n")
	if s := CheckDocker(context.Background()); s.State != DockerReady {
		t.Fatalf("ready: %+v", s)
	}
}

func fixEnv(goos string, have ...string) FixEnv {
	return FixEnv{GOOS: goos, User: "pat", Getenv: func(string) string { return "" },
		LookPath: func(n string) (string, error) {
			for _, h := range have {
				if h == n {
					return "/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}}
}

func TestDockerFixPerSystem(t *testing.T) {
	cases := []struct {
		name  string
		state DockerState
		env   FixEnv
		want  string // the command, "" for none
	}{
		{"linux apt", DockerNoBinary, fixEnv("linux", "apt-get", "sudo"), "sudo apt-get install -y docker.io"},
		{"linux dnf", DockerNoBinary, fixEnv("linux", "dnf"), "sudo dnf install -y moby-engine"},
		{"linux other", DockerNoBinary, fixEnv("linux"), ""},
		{"mac brew", DockerNoBinary, fixEnv("darwin", "brew"), "brew install --cask docker"},
		{"mac no brew", DockerNoBinary, fixEnv("darwin"), ""},
		{"windows winget", DockerNoBinary, fixEnv("windows", "winget"), "winget install -e --id Docker.DockerDesktop"},
		{"linux start", DockerStopped, fixEnv("linux"), "sudo systemctl start docker"},
		{"mac start", DockerStopped, fixEnv("darwin"), "open -a Docker"},
		{"windows start", DockerStopped, fixEnv("windows"), `cmd /c start "" "C:\Program Files\Docker\Docker\Docker Desktop.exe"`},
		{"linux denied", DockerDenied, fixEnv("linux", "sudo"), "sudo usermod -aG docker pat"},
		{"mac denied", DockerDenied, fixEnv("darwin"), ""},
	}
	for _, c := range cases {
		f := DockerFixFor(c.state, c.env)
		if f.Display() != c.want {
			t.Errorf("%s: %q, want %q", c.name, f.Display(), c.want)
		}
		if f.Problem == "" || f.Note == "" {
			t.Errorf("%s: no words: %+v", c.name, f)
		}
		if c.want == "" && f.Docs == "" {
			t.Errorf("%s: no command and no docs link", c.name)
		}
		for _, a := range f.Argv {
			if strings.ContainsAny(a, "|;&$`") && !strings.HasSuffix(a, ".exe") {
				t.Errorf("%s: argument %q looks like shell", c.name, a)
			}
		}
	}
	if DockerFixFor(DockerDenied, fixEnv("linux", "sudo")).Wait {
		t.Error("a permission fix needs a new login, not a wait")
	}
}

func TestWaitForDockerCarriesOnWhenItAnswers(t *testing.T) {
	dir := t.TempDir()
	// the daemon answers on the third call
	scriptDocker(t, "n=$(cat '"+dir+"/n' 2>/dev/null || echo 0); n=$((n+1)); echo $n > '"+dir+"/n'; if [ $n -ge 3 ]; then echo 27; else echo 'Cannot connect' >&2; exit 1; fi\n")
	if s := WaitForDocker(context.Background(), 10*time.Second, 10*time.Millisecond); s.State != DockerReady {
		t.Fatalf("%+v", s)
	}
	// never answers: gives up at the timeout
	scriptDocker(t, "echo 'Cannot connect' >&2; exit 1\n")
	start := time.Now()
	if s := WaitForDocker(context.Background(), 100*time.Millisecond, 20*time.Millisecond); s.State != DockerStopped || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v", s)
	}
	// cancelled
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s := WaitForDocker(ctx, time.Hour, time.Hour); s.State == DockerReady {
		t.Fatal("cancelled wait")
	}
}

func TestPlanListenerSetupChoices(t *testing.T) {
	a := newApp(t)
	oldGW, oldHost, oldCan, oldProbe := dockerBridgeGateway, hostGatewayIP, canListen, probeLoopback
	t.Cleanup(func() {
		dockerBridgeGateway, hostGatewayIP, canListen, probeLoopback = oldGW, oldHost, oldCan, oldProbe
	})
	hostGatewayIP = func() string { return "" }
	dockerBridgeGateway = func() (string, error) { return "127.0.0.1", nil }
	canListen = func(string) bool { return true }
	s := a.PlanListenerSetup(context.Background(), "img")
	if !s.Bridge || s.NeedsConfirm || !strings.HasPrefix(s.Listen, "127.0.0.1:") {
		t.Fatalf("bridge: %+v", s)
	}
	// Docker Desktop: no bridge address here; the probe decides
	dockerBridgeGateway = func() (string, error) { return "", errors.New("none") }
	probeLoopback = func(context.Context, string, int) bool { return true }
	if s := a.PlanListenerSetup(context.Background(), "img"); !s.Loopback || s.NeedsConfirm || !strings.HasPrefix(s.Listen, "127.0.0.1:") {
		t.Fatalf("loopback: %+v", s)
	}
	probeLoopback = func(context.Context, string, int) bool { return false }
	if s := a.PlanListenerSetup(context.Background(), "img"); !s.NeedsConfirm || !strings.HasPrefix(s.Listen, ":") {
		t.Fatalf("all interfaces: %+v", s)
	}
	// the all-interfaces choice is never applied unconfirmed
	if _, err := a.ApplyListenerSetup(ListenerSetup{Listen: ":7443", NeedsConfirm: true}, false, nil); err == nil {
		t.Fatal("applied without confirmation")
	}
	if a.WS.LiveControl().Listen != "" {
		t.Fatal("listener changed")
	}
	if r, err := a.ApplyListenerSetup(ListenerSetup{Listen: "127.0.0.1:7555", Loopback: true}, false, nil); err != nil || r.Listen != "127.0.0.1:7555" {
		t.Fatalf("%+v %v", r, err)
	}
	if a.WS.LiveControl().Listen != "127.0.0.1:7555" {
		t.Fatalf("listen = %q", a.WS.LiveControl().Listen)
	}
	// already set: nothing changes
	if r, _ := a.ApplyListenerSetup(ListenerSetup{Listen: ":9"}, true, nil); r.Listen != "127.0.0.1:7555" {
		t.Fatalf("overwrote: %+v", r)
	}
}

func TestFreePortSkipsATakenPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	taken := l.Addr().(*net.TCPAddr).Port
	if p := freePort("127.0.0.1", taken); p == taken || p == 0 {
		t.Fatalf("got %d", p)
	}
}
