// Package safefs is how the host touches a folder an agent can write (an
// agent's own folder, and the transcripts folder inside it). Treat that folder
// as hostile: any entry may be a symlink, a FIFO or a huge sparse file, and
// can be swapped at any moment. Every access goes through a Dir, which
//
//   - refuses a folder that is itself a symlink,
//   - works through an os.Root, so no link can lead out of the folder,
//   - opens files without following links and without blocking
//     (O_NOFOLLOW|O_NONBLOCK on unix), then checks the open handle is a regular
//     file, and reads with a size cap,
//   - writes through a temp file whose mode is set on the open handle before the
//     rename, never by path afterwards.
package safefs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"
)

// ErrNotRegular is returned for an entry that is not a plain file.
var ErrNotRegular = errors.New("not a regular file")

// Dir is an opened, trusted-as-hostile folder.
type Dir struct{ r *os.Root }

func realDir(fi os.FileInfo, name string) error {
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink: refusing to follow it", name)
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", name)
	}
	return nil
}

// Open opens path, then each sub folder in turn, refusing any that is a link.
// A missing folder is an error satisfying errors.Is(err, os.ErrNotExist).
func Open(path string, subs ...string) (*Dir, error) { return open(path, false, subs) }

// OpenCreate is Open that makes missing sub folders (mode 0700).
func OpenCreate(path string, subs ...string) (*Dir, error) { return open(path, true, subs) }

func open(path string, create bool, subs []string) (*Dir, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if err := realDir(fi, path); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if err := sameAs(r, fi, path); err != nil {
		r.Close()
		return nil, err
	}
	for _, s := range subs {
		fi, err := r.Lstat(s)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = r.Mkdir(s, 0o700); err == nil {
				fi, err = r.Lstat(s)
			}
		}
		if err == nil {
			err = realDir(fi, filepath.Join(path, s))
		}
		if err != nil {
			r.Close()
			return nil, err
		}
		next, err := r.OpenRoot(s)
		r.Close()
		if err != nil {
			return nil, err
		}
		// The folder we opened must be the one the Lstat described: a swap
		// between the two (a link put in place of the folder) is refused.
		if err := sameAs(next, fi, filepath.Join(path, s)); err != nil {
			next.Close()
			return nil, err
		}
		r = next
	}
	return &Dir{r}, nil
}

// sameAs checks the opened folder is the very one Lstat described.
func sameAs(r *os.Root, lstat os.FileInfo, name string) error {
	fi, err := r.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(lstat, fi) {
		return fmt.Errorf("%s changed while it was being opened: refusing it", name)
	}
	return nil
}

var tmpRe = regexp.MustCompile(`^\.tmp-[0-9]+-[0-9]+$`)

// RemoveStaleTemps deletes the temp files WriteFile leaves when a process dies
// mid-write: only names of that exact pattern, and only when older than
// minAge, so another process's write in flight is left alone.
func (d *Dir) RemoveStaleTemps(minAge time.Duration) {
	names, _, err := d.Names(10000)
	if err != nil {
		return
	}
	for _, n := range names {
		if !tmpRe.MatchString(n) {
			continue
		}
		if fi, err := d.r.Lstat(n); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) >= minAge {
			_ = d.r.Remove(n)
		}
	}
}

// Close releases the folder.
func (d *Dir) Close() { _ = d.r.Close() }

// Lstat describes an entry without following a link.
func (d *Dir) Lstat(name string) (os.FileInfo, error) { return d.r.Lstat(name) }

func (d *Dir) openRead(name string) (*os.File, error) {
	f, err := d.r.OpenFile(name, os.O_RDONLY|readFlags, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s: %w", name, ErrNotRegular)
	}
	// A hard link to a file outside the folder (a token, a key) is a regular
	// file with another name: refuse any file with more than one link, on every
	// platform where the count is available.
	if n, _, ok := linkInfo(fi); ok && n > 1 {
		f.Close()
		return nil, fmt.Errorf("%s: %w", name, ErrLinked)
	}
	return f, nil
}

// ErrLinked is returned for a file with more than one hard link.
var ErrLinked = errors.New("file has more than one hard link")

// ReadOwned is ReadFile that also requires the file to belong to the same
// owner as the folder (where the owner is available), checked on the open
// descriptor. It is how files are copied out of an agent's folder.
func (d *Dir) ReadOwned(name string, max int64) (data []byte, cut bool, err error) {
	f, err := d.openRead(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if _, uid, ok := linkInfo(fi); ok {
		if dfi, err := d.r.Stat("."); err == nil {
			if _, duid, ok2 := linkInfo(dfi); ok2 && duid != uid {
				return nil, false, fmt.Errorf("%s: owned by another user than its folder", name)
			}
		}
	}
	data, err = io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > max {
		return data[:max], true, nil
	}
	return data, false, nil
}

// ReadFile reads at most max bytes of a regular file. cut says the file was
// longer. It never blocks on a FIFO and never follows a link.
func (d *Dir) ReadFile(name string, max int64) (data []byte, cut bool, err error) {
	f, err := d.openRead(name)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > max {
		return data[:max], true, nil
	}
	return data, false, nil
}

// Names lists up to max entry names (a hostile folder cannot make this grow
// without bound); more says there were more entries.
func (d *Dir) Names(max int) (names []string, more bool, err error) {
	f, err := d.r.Open(".")
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	for len(names) < max {
		ents, err := f.ReadDir(1000)
		for _, e := range ents {
			names = append(names, e.Name())
		}
		if errors.Is(err, io.EOF) {
			return names, false, nil
		}
		if err != nil {
			return names, false, err
		}
	}
	return names, true, nil
}

var tmpSeq atomic.Uint64

// WriteFile replaces name with data, atomically, with the given mode. The mode
// is set on the temp file's open handle before the rename.
func (d *Dir) WriteFile(name string, data []byte, mode os.FileMode) error {
	tmp := fmt.Sprintf(".tmp-%d-%d", os.Getpid(), tmpSeq.Add(1))
	f, err := d.r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = d.r.Rename(tmp, name)
	}
	if err != nil {
		_ = d.r.Remove(tmp)
	}
	return err
}

// Create makes a new file for appending (it must not exist).
func (d *Dir) Create(name string, mode os.FileMode) (*os.File, error) {
	return d.r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND|createFlags, mode)
}

// Remove deletes an entry (a link is removed, not followed).
func (d *Dir) Remove(name string) error { return d.r.Remove(name) }

// OpenAppend opens name for appending, creating it (with mode) if it does not
// exist. A link or a FIFO is refused, and the open handle is checked to be a
// regular file, like every other access here.
func (d *Dir) OpenAppend(name string, mode os.FileMode) (*os.File, error) {
	f, err := d.r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND|appendFlags, mode)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = ErrNotRegular
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Chmod sets the mode of an entry of the folder (".": the folder itself) by
// the opened handle's root, never by a path that could have been swapped.
func (d *Dir) Chmod(name string, mode os.FileMode) error { return d.r.Chmod(name, mode) }

// RemoveAll deletes an entry and everything under it, without following links
// out of the folder.
func (d *Dir) RemoveAll(name string) error { return d.r.RemoveAll(name) }
