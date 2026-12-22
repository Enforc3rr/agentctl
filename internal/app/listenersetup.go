package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"time"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// ListenerSetup is what agentctl will set so containers on this machine can
// reach `agentctl serve` (control.listen), chosen with the least exposure:
//  1. the docker bridge address (Linux): only containers and this host;
//  2. 127.0.0.1, when a probe container shows host.docker.internal reaches the
//     host's loopback (Docker Desktop);
//  3. every interface, which opens a port to the network: NeedsConfirm, and
//     the user must say yes first.
type ListenerSetup struct {
	Listen       string
	Bridge       bool
	Loopback     bool
	NeedsConfirm bool
	Note         string
}

// probeLoopback is whether a container started from image reaches a listener
// on the host's 127.0.0.1:port through host.docker.internal. A variable so
// tests need no Docker.
var probeLoopback = func(ctx context.Context, image string, port int) bool {
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	// bash's /dev/tcp: the agent image has bash and no curl or nc.
	err = exec.CommandContext(ctx, runtime.DockerBin(), "run", "--rm", "--pull=never", "--add-host", dockerHostName+":host-gateway",
		"--entrypoint", "bash", image, "-c", "exec 3<>/dev/tcp/"+dockerHostName+"/"+strconv.Itoa(port)).Run()
	return err == nil
}

// freePort is want when host can bind it, else a free port picked by the
// system.
func freePort(host string, want int) int {
	if l, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(want))); err == nil {
		l.Close()
		return want
	}
	l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		return want
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// PlanListenerSetup picks control.listen for Docker agents. probeImage is an
// image with bash to run the loopback probe in (the agent image, built first);
// "" skips the probe. It changes nothing.
func (a *App) PlanListenerSetup(ctx context.Context, probeImage string) ListenerSetup {
	gw := hostGatewayIP()
	if gw == "" {
		gw, _ = dockerBridgeGateway()
	}
	if gw != "" && canListen(net.JoinHostPort(gw, "0")) {
		port := freePort(gw, DefaultDockerPort)
		return ListenerSetup{Listen: net.JoinHostPort(gw, strconv.Itoa(port)), Bridge: true,
			Note: "Listens on " + gw + ", the address containers use to reach this machine, and on no other network interface."}
	}
	if probeImage != "" {
		port := freePort("127.0.0.1", DefaultDockerPort)
		if probeLoopback(ctx, probeImage, port) {
			return ListenerSetup{Listen: "127.0.0.1:" + strconv.Itoa(port), Loopback: true,
				Note: "Listens on this machine only (127.0.0.1); Docker Desktop lets containers reach it."}
		}
	}
	port := freePort("", DefaultDockerPort)
	return ListenerSetup{Listen: ":" + strconv.Itoa(port), NeedsConfirm: true,
		Note: fmt.Sprintf("Containers can only reach this machine through every network interface here, so port %d is open to your network. Firewall it to what needs it. Agents still need their token and TLS.", port)}
}

// ListenerResult says what ApplyListenerSetup did about serve.
type ListenerResult struct {
	Listen string
	// Restarted: the built-in serve was restarted to bind the port.
	Restarted bool
	// OtherServe: serve runs as another process; the user must restart it.
	OtherServe bool
}

// OtherServeNote is the one sentence for ListenerResult.OtherServe.
const OtherServeNote = "`agentctl serve` runs as another process: restart it to open the port."

// ApplyListenerSetup sets control.listen to s.Listen (an all-interfaces
// listener only when confirmed) and restarts serve when agentctl owns it,
// without a question. When control.listen is already set it changes nothing.
func (a *App) ApplyListenerSetup(s ListenerSetup, confirmed bool, logf func(string, ...any)) (ListenerResult, error) {
	if cur := a.WS.LiveControl().Listen; control.ListenPort(cur) != 0 {
		return ListenerResult{Listen: cur}, nil
	}
	if s.NeedsConfirm && !confirmed {
		return ListenerResult{}, errors.New("opening the port on every network interface needs your confirmation")
	}
	if _, err := a.ConfigSet("control.listen", s.Listen); err != nil {
		return ListenerResult{}, err
	}
	res := ListenerResult{Listen: s.Listen}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	switch {
	case a.HasBuiltinServe():
		if _, err := a.RestartBuiltinServe(logf); err != nil {
			return res, fmt.Errorf("the listener is saved, but serve could not restart: %w", err)
		}
		res.Restarted = true
	case a.ServeState().Mode == "running":
		res.OtherServe = true
	}
	return res, nil
}
