package app

import (
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/control"
	"github.com/Enforc3rr/agentctl/internal/runtime"
)

// DefaultDockerPort is the port the launch form proposes for the listener.
const DefaultDockerPort = 7443

// DockerListenerPlan is what "enable the listener for Docker" would set.
type DockerListenerPlan struct {
	// Listen is the value for control.listen.
	Listen string
	// Bridge is true when Listen is the docker bridge address only; false
	// means every interface, which needs a firewall.
	Bridge bool
	// Note explains the choice in one sentence.
	Note string
}

// dockerBridgeGateway is the address containers reach the host at, from the
// default bridge network. A variable so tests can replace it.
var dockerBridgeGateway = func() (string, error) {
	out, err := exec.Command(runtime.DockerBin(), "network", "inspect", "bridge", "--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}").Output()
	if err != nil {
		return "", err
	}
	for _, f := range strings.Fields(string(out)) {
		if ip := net.ParseIP(f); ip != nil && ip.To4() != nil {
			return f, nil
		}
	}
	return "", fmt.Errorf("no IPv4 gateway on the docker bridge network")
}

// canListen reports whether this machine can bind addr:port (so the bridge
// address exists here: on Docker Desktop it lives inside a VM and does not).
var canListen = func(addr string) bool {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

// PlanDockerListener picks control.listen for Docker agents: the docker bridge
// gateway on port 7443 (only containers and this host can reach it) when that
// address is bindable here, otherwise every interface on that port, with a
// firewall warning in Note. It changes nothing.
func (a *App) PlanDockerListener() DockerListenerPlan {
	port := strconv.Itoa(DefaultDockerPort)
	if gw, err := dockerBridgeGateway(); err == nil && canListen(net.JoinHostPort(gw, "0")) {
		return DockerListenerPlan{Listen: net.JoinHostPort(gw, port), Bridge: true,
			Note: "listens on the docker bridge address " + gw + " only, so just containers on this machine can reach it"}
	}
	return DockerListenerPlan{Listen: ":" + port,
		Note: "listens on every network interface (the docker bridge address is not available on this machine, e.g. Docker Desktop); firewall port " + port + " to what needs it"}
}

// EnableDockerListener applies PlanDockerListener when control.listen is empty
// and returns the plan. When a listener is already set it returns an error and
// changes nothing. serve must be restarted to bind it (see RestartBuiltinServe).
func (a *App) EnableDockerListener() (DockerListenerPlan, error) {
	if control.ListenPort(a.WS.LiveControl().Listen) != 0 {
		return DockerListenerPlan{}, fmt.Errorf("control.listen is already %s", a.WS.LiveControl().Listen)
	}
	p := a.PlanDockerListener()
	if _, err := a.ConfigSet("control.listen", p.Listen); err != nil {
		return p, err
	}
	return p, nil
}
