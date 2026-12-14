package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Enforc3rr/agentctl/internal/workspace"
)

// evalExisting resolves symlinks in p. A tail that does not exist yet is kept
// as is, after resolving the deepest part that does.
func evalExisting(p string) (string, error) {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; cur = filepath.Dir(cur) {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		if filepath.Dir(cur) == cur {
			return p, nil
		}
	}
}

func within(p, root string) bool {
	r, err := filepath.Rel(root, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

// checkManagedWorkdir resolves the working folder (symlinks in it and in every
// parent) and returns the resolved path, which is the one to use and mount. It
// refuses a folder that resolves to, into or around the workspace's per-machine
// folder (tokens, credentials, every agent's folder), the identity file's folder (any folder containing the file), or the home folder itself (or a folder containing it). The
// default folder is allowed, but only if it still resolves inside the agent's
// own folder (the agent can write there, so it could have been replaced by a link).
func checkManagedWorkdir(wd, def, local string) (string, error) {
	if strings.Contains(wd, ",") {
		return "", errors.New("the working folder's path must not contain a comma")
	}
	rwd, err := evalExisting(wd)
	if err != nil {
		return "", fmt.Errorf("working folder %s: %w", wd, err)
	}
	rlocal, err := evalExisting(local)
	if err != nil {
		return "", err
	}
	if wd == def {
		ragent, err := evalExisting(filepath.Dir(def))
		if err != nil || !within(rwd, ragent) {
			return "", fmt.Errorf("the default working folder %s resolves to %s, outside the agent's folder", wd, rwd)
		}
		return rwd, nil
	}
	if within(rwd, rlocal) || within(rlocal, rwd) || rwd == rlocal {
		return "", fmt.Errorf("working folder %s (resolves to %s) must not contain or be inside %s (it holds tokens and credentials)", wd, rwd, rlocal)
	}
	if id, err := workspace.IdentityPath(); err == nil {
		if rid, err := evalExisting(id); err == nil && within(rid, rwd) {
			return "", fmt.Errorf("working folder %s (resolves to %s) must not contain your identity file %s", wd, rwd, id)
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rh, err := evalExisting(home); err == nil && (rwd == rh || within(rh, rwd)) {
			return "", fmt.Errorf("working folder %s must not be your home folder or contain it: use a folder inside it", wd)
		}
	}
	return rwd, nil
}
