package app

import (
	"encoding/json"
	"os"
	"path/filepath"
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

// SaveAIPanelPct remembers the AI panel width; errors are ignored.
func SaveAIPanelPct(pct int) {
	p := tuiPrefsPath()
	if p == "" {
		return
	}
	b, _ := json.Marshal(tuiPrefs{AIPanelPct: pct})
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = os.WriteFile(p, b, 0o600)
	}
}
