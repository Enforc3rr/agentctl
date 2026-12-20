package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Per-machine TUI preferences live in the user cache folder (never in
// agentctl.yaml): AGENTCTL_CACHE_DIR/tui.json or <user cache>/agentctl/tui.json.
type tuiPrefs struct {
	AIPanelPct int `json:"ai_panel_pct"`
}

func tuiPrefsPath() string {
	d := downloadCacheDir()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "tui.json")
}

// AIPanelPct returns the saved AI panel width in percent, or 0 when there is
// none or it is not a valid 30 to 80 (read errors are ignored).
func AIPanelPct() int {
	p := tuiPrefsPath()
	if p == "" {
		return 0
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	var t tuiPrefs
	if json.Unmarshal(b, &t) != nil || t.AIPanelPct < 30 || t.AIPanelPct > 80 {
		return 0
	}
	return t.AIPanelPct
}

// SaveAIPanelPct remembers the AI panel width. It writes only when the value
// changes, through a temp file and a rename. Errors never reach the user:
// they go to tui.log in the same folder.
func SaveAIPanelPct(pct int) {
	p := tuiPrefsPath()
	if p == "" || AIPanelPct() == pct {
		return
	}
	if err := writeTUIPrefs(p, pct); err != nil {
		logTUI(filepath.Dir(p), "save tui.json: "+err.Error())
	}
}

func writeTUIPrefs(p string, pct int) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(tuiPrefs{AIPanelPct: pct})
	f, err := os.CreateTemp(dir, "tui-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o600)
	}
	if err == nil {
		err = os.Rename(name, p)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

func logTUI(dir, msg string) {
	f, err := os.OpenFile(filepath.Join(dir, "tui.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), msg)
}

// LogDetail appends a full error to tui.log in the workspace's local folder.
func (a *App) LogDetail(msg string) {
	if a == nil || a.WS == nil {
		return
	}
	dir := a.WS.LocalPath()
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	logTUI(dir, msg)
}
