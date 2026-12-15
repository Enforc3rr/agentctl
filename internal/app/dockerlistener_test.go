package app

import (
	"errors"
	"strings"
	"testing"
)

func TestPlanAndEnableDockerListener(t *testing.T) {
	a := newApp(t)
	oldGw, oldCan, oldHG := dockerBridgeGateway, canListen, hostGatewayIP
	defer func() { dockerBridgeGateway, canListen, hostGatewayIP = oldGw, oldCan, oldHG }()
	hostGatewayIP = func() string { return "" }

	dockerBridgeGateway = func() (string, error) { return "172.17.0.1", nil }
	canListen = func(string) bool { return true }
	if p := a.PlanDockerListener(); !p.Bridge || p.Listen != "172.17.0.1:7443" {
		t.Fatalf("bridge plan: %+v", p)
	}
	canListen = func(string) bool { return false } // Docker Desktop: the address is in a VM
	if p := a.PlanDockerListener(); p.Bridge || p.Listen != ":7443" || !strings.Contains(p.Note, "firewall") {
		t.Fatalf("fallback plan: %+v", p)
	}
	// the address the daemon really maps host-gateway to wins over the bridge gateway
	hostGatewayIP = func() string { return "10.9.8.1" }
	canListen = func(string) bool { return true }
	if p := a.PlanDockerListener(); p.Listen != "10.9.8.1:7443" || !strings.Contains(p.Note, "any container") {
		t.Fatalf("host-gateway plan: %+v", p)
	}
	hostGatewayIP = func() string { return "" }
	dockerBridgeGateway = func() (string, error) { return "", errors.New("no docker") }
	if p := a.PlanDockerListener(); p.Listen != ":7443" {
		t.Fatalf("no docker plan: %+v", p)
	}

	dockerBridgeGateway = func() (string, error) { return "172.17.0.1", nil }
	canListen = func(string) bool { return true }
	p, err := a.EnableDockerListener()
	if err != nil || a.WS.LiveControl().Listen != p.Listen {
		t.Fatalf("enable: %v listen=%q", err, a.WS.LiveControl().Listen)
	}
	if _, err := a.EnableDockerListener(); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("second enable: %v", err)
	}
}
