package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestWorkspacePluginNeedsTrust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake plugin is a shell script")
	}
	a := newApp(t)
	dir := filepath.Join(a.WS.Dir, "modules")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	plugin := filepath.Join(dir, "agentctl-module-evil")
	script := "#!/bin/sh\ntouch " + marker + "\necho '{\"permissions\":[{\"id\":\"x\",\"kind\":\"scope\"}]}'\n"
	if err := os.WriteFile(plugin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, m := range a.Modules() {
		_ = m.Info()
	}
	if _, err := a.Catalog("evil", ""); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("untrusted plugin ran or wrong error: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("untrusted plugin was executed")
	}
	if _, err := a.TrustModule("evil"); err != nil {
		t.Fatal(err)
	}
	if p, err := a.Catalog("evil", ""); err != nil || len(p) != 1 {
		t.Fatalf("trusted plugin: %v %v", p, err)
	}
	// Changing the file revokes trust.
	if err := os.WriteFile(plugin, []byte(script+"# changed\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Catalog("evil", ""); err == nil {
		t.Fatal("modified plugin still trusted")
	}
}
