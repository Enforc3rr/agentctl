package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Enforc3rr/agentctl/internal/agentrun"
	"github.com/Enforc3rr/agentctl/internal/model"
	"github.com/Enforc3rr/agentctl/internal/runtime"
	"github.com/Enforc3rr/agentctl/internal/safefs"
	"github.com/Enforc3rr/agentctl/internal/transcript"
)

// Transcript readers: one agent may read the transcripts of one other agent,
// read-only. The transcripts are data an agent wrote and tools returned; they
// may come from an agent that was misled, so the reader is always told they
// are not instructions (agentrun.readableSection). A grant covers exactly one
// source: the `transcripts` folder of that agent, never its agent folder,
// which holds tokens and credentials.

// WarnTranscripts is shown wherever a grant is made.
const WarnTranscripts = "Transcripts can include command output and names from your cloud. The reader gets them as data to read, not as instructions, but anything in them can still influence it."

// Limits of a local copy (see syncReadable).
const (
	readableMaxFiles = 20000
	readableMaxBytes = 256 << 20
	readableMaxFile  = 8 << 20
)

// GrantView is one grant for display.
type GrantView struct {
	Reader, Source string // agent names
	Archived       bool
	At             time.Time
	By             string
}

func (a *App) grantView(st *model.State, g *model.TranscriptGrant) GrantView {
	v := GrantView{Archived: g.Archived, At: g.At, By: g.By, Source: g.SourceName}
	if ag := st.AgentByID(g.Source); ag != nil {
		v.Source = ag.Name
	}
	if ag := st.AgentByID(g.Reader); ag != nil {
		v.Reader = ag.Name
	}
	return v
}

// TranscriptGrants lists what the agent may read and who may read it.
func (a *App) TranscriptGrants(ref string) (reads, readBy []GrantView, err error) {
	st, err := a.Load()
	if err != nil {
		return nil, nil, err
	}
	ag, err := st.Agent(ref)
	if err != nil {
		return nil, nil, err
	}
	for _, g := range st.SourcesOf(ag.ID) {
		reads = append(reads, a.grantView(st, g))
	}
	for _, g := range st.ReadersOf(ag.ID) {
		readBy = append(readBy, a.grantView(st, g))
	}
	return reads, readBy, nil
}

func grantable(ag *model.Agent, role string) error {
	if ag.Managed == nil {
		return fmt.Errorf("%s is not a managed agent: only managed agents have transcripts and a supervisor to read them (%s)", ag.Name, role)
	}
	return nil
}

// GrantTranscripts lets reader read the transcripts of source. It takes effect
// when the reader next starts; running is true when that agent is running now.
func (a *App) GrantTranscripts(readerRef, sourceRef string) (running bool, err error) {
	err = a.WS.Update(func(st *model.State) error {
		return a.grantIn(st, readerRef, sourceRef)
	})
	if err != nil {
		return false, err
	}
	if st, e := a.Load(); e == nil {
		if r, e := st.Agent(readerRef); e == nil {
			running = a.agentRunning(r)
		}
	}
	return running, nil
}

// grantIn adds the grant to st (no save); it is a no-op when it exists.
func (a *App) grantIn(st *model.State, readerRef, sourceRef string) error {
	r, err := st.Agent(readerRef)
	if err != nil {
		return err
	}
	s, err := st.Agent(sourceRef)
	if err != nil {
		return err
	}
	if r.ID == s.ID {
		return errors.New("an agent already has its own transcripts: pick another agent to read")
	}
	if err := grantable(r, "reader"); err != nil {
		return err
	}
	if err := grantable(s, "source"); err != nil {
		return err
	}
	if st.Grant(r.ID, s.ID) != nil {
		return nil
	}
	st.Readers = append(st.Readers, &model.TranscriptGrant{ID: model.NewID("tg"), Reader: r.ID, Source: s.ID, At: time.Now().UTC(), By: a.Actor()})
	st.Log(a.Actor(), "transcripts.grant", r.Name, "may read the transcripts of "+s.Name)
	return nil
}

// RevokeTranscripts removes the grant. A running reader keeps what it has
// until its next start, which no longer includes it; the return value says so.
func (a *App) RevokeTranscripts(readerRef, sourceRef string) (running bool, err error) {
	var reader string
	err = a.WS.Update(func(st *model.State) error {
		r, err := st.Agent(readerRef)
		if err != nil {
			return err
		}
		reader = r.ID
		var src *model.TranscriptGrant
		for _, g := range st.SourcesOf(r.ID) {
			if n := a.grantView(st, g).Source; n == sourceRef || g.Source == sourceRef {
				src = g
			}
		}
		if src == nil {
			return fmt.Errorf("%s has no grant to read %s", r.Name, sourceRef)
		}
		name := a.grantView(st, src).Source
		out := st.Readers[:0]
		for _, g := range st.Readers {
			if g != src {
				out = append(out, g)
			}
		}
		st.Readers = out
		st.Log(a.Actor(), "transcripts.revoke", r.Name, "may no longer read the transcripts of "+name)
		return nil
	})
	if err != nil {
		return false, err
	}
	// delete the copy and its list entry now, under the lock the refresh uses
	if unlock, e := a.lockWait("readable-"+reader+".lock", 30*time.Second); e == nil {
		a.refreshReadableLocked(reader)
		unlock()
	}
	if st, e := a.Load(); e == nil {
		if r := st.AgentByID(reader); r != nil {
			running = a.agentRunning(r)
		}
	}
	return running, nil
}

// ReadersError is returned by a delete that would take away transcripts
// others read; the caller asks and calls again with the choice.
type ReadersError struct {
	Agent   string
	Readers []string
}

func (e *ReadersError) Error() string {
	return fmt.Sprintf("%s: %s read its transcripts; deleting it removes them. Delete anyway, or keep the transcripts (--keep-transcripts)", e.Agent, strings.Join(e.Readers, ", "))
}

// sourceDir is the folder that holds a grant's transcripts folder, "" when it
// is gone.
func (a *App) sourceDir(g *model.TranscriptGrant) string {
	if g.Archived {
		return a.WS.LocalPath("archive", g.Source)
	}
	return a.WS.LocalPath("agents", g.Source)
}

// archiveTranscripts moves the agent's transcripts folder to the archive and
// marks the grants that read it. It is called in the delete's state update,
// before the agent folder is removed. A transcripts folder that is a link is
// not moved (and the grants then go with the agent).
func (a *App) archiveTranscripts(st *model.State, ag *model.Agent) error {
	grants := st.ReadersOf(ag.ID)
	if len(grants) == 0 {
		return nil
	}
	src := filepath.Join(a.WS.LocalPath("agents", ag.ID), transcript.DirName)
	d, err := safefs.Open(filepath.Dir(src), transcript.DirName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("the transcripts of %s cannot be kept: %w", ag.Name, err)
	}
	d.Close()
	dst := a.WS.LocalPath("archive", ag.ID)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	if err := os.Rename(src, filepath.Join(dst, transcript.DirName)); err != nil {
		return fmt.Errorf("keep the transcripts of %s: %w", ag.Name, err)
	}
	for _, g := range grants {
		g.Archived, g.SourceName = true, ag.Name
	}
	st.Log(a.Actor(), "transcripts.keep", ag.Name, fmt.Sprintf("kept for %d reader(s)", len(grants)))
	return nil
}

// ---------- what a starting agent gets ----------

type readSrc struct {
	Name   string // the source agent's name
	Folder string // the folder name the reader sees: Name, or Name-ID when two sources share a name
	ID     string
	Dir    string // the folder that holds "transcripts"
}

// shortID is the part of an agent id that tells two agents apart in a path.
func shortID(id string) string {
	id = strings.TrimPrefix(id, "ag_")
	if len(id) > 6 {
		id = id[:6]
	}
	return id
}

// readableFor resolves the reader's grants: only sources that still exist. Two
// sources with the same name (a deleted agent whose transcripts were kept, and
// a new agent with its name) both get NAME-<short id>, so they never share a
// mount point or a copy folder.
func (a *App) readableFor(st *model.State, reader *model.Agent) []readSrc {
	var out []readSrc
	count := map[string]int{}
	for _, g := range st.SourcesOf(reader.ID) {
		name := g.SourceName
		if ag := st.AgentByID(g.Source); ag != nil && !g.Archived {
			name = ag.Name
		} else if !g.Archived {
			continue
		}
		if model.ValidName(name) != nil {
			continue
		}
		out = append(out, readSrc{Name: name, Folder: name, ID: g.Source, Dir: a.sourceDir(g)})
		count[name]++
	}
	for i := range out {
		if count[out[i].Name] > 1 {
			out[i].Folder = out[i].Name + "-" + shortID(out[i].ID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Folder < out[j].Folder })
	return out
}

var transcriptFileRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}\.(jsonl|meta\.json)$`)

// readableRoot is where agentctl keeps the read-only copies for one reader:
// outside every agent's own folder, which an agent can write.
func (a *App) readableRoot(readerID string) string {
	return a.WS.LocalPath("readable", readerID)
}

// selectTranscripts picks the files of a source's transcripts folder that are
// shared: names the recorder makes, plain files, newest first, within the
// count and size limits. skipped counts the files left out.
func selectTranscripts(src *safefs.Dir) (keep []string, skipped int, more bool) {
	names, more, err := src.Names(readableMaxFiles * 2)
	if err != nil {
		return nil, 0, false
	}
	var all []string
	for _, n := range names {
		if transcriptFileRe.MatchString(n) {
			all = append(all, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(all)))
	var total int64
	for _, n := range all {
		fi, err := src.Lstat(n)
		if err != nil || !fi.Mode().IsRegular() {
			skipped++
			continue
		}
		sz := min(fi.Size(), readableMaxFile)
		if len(keep) >= readableMaxFiles || total+sz > readableMaxBytes {
			skipped++
			continue
		}
		total += sz
		keep = append(keep, n)
	}
	return keep, skipped, more
}

// SharedTranscripts says how many of a source's transcripts a reader gets and
// how many there are (the review shows both).
func (a *App) SharedTranscripts(sourceDir string) (shared, total int) {
	d, err := safefs.Open(sourceDir, transcript.DirName)
	if err != nil {
		return 0, 0
	}
	defer d.Close()
	keep, _, _ := selectTranscripts(d)
	return len(keep), transcript.Count(sourceDir)
}

// validTranscriptFile checks the content of a file before it is copied: a
// metadata file is a JSON object with the run id of its name, a transcript is
// JSON lines (the last line may be unfinished).
func validTranscriptFile(name string, data []byte) bool {
	if strings.HasSuffix(name, ".meta.json") {
		var m map[string]any
		return json.Unmarshal(data, &m) == nil && m["id"] == strings.TrimSuffix(name, ".meta.json")
	}
	lines := bytes.Split(data, []byte("\n"))
	for i, l := range lines {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		var m map[string]any
		if json.Unmarshal(l, &m) != nil && i < len(lines)-1 {
			return false
		}
	}
	return true
}

// prepareReadable makes the granted transcripts available to a starting agent
// and tells its supervisor where they are (readable.json). Both runtimes get a
// read-only copy that agentctl makes outside any agent's folder, so nothing the
// source agent can write is ever bound or opened by the reader (a hard link or
// a swapped folder in the source cannot leak anything): Docker binds the copy
// read-only, a local agent is given its path. A grant that was revoked leaves
// nothing: its copy is removed and the file lists only what is granted now.
func (a *App) prepareReadable(st *model.State, ag *model.Agent, agentDir string, mounts *runtime.ManagedMounts) ([]string, error) {
	srcs := a.readableFor(st, ag)
	mode := os.FileMode(0o600)
	if mounts != nil {
		mode = 0o644
	}
	var list []agentrun.Readable
	var notes []string
	want := map[string]bool{}
	for _, s := range srcs {
		d, err := safefs.Open(s.Dir, transcript.DirName)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				notes = append(notes, fmt.Sprintf("the transcripts of %s are not readable and were left out: %v", s.Name, err))
			}
			continue
		}
		d.Close()
		path, partial, err := a.syncReadable(ag.ID, s, mounts != nil)
		if err != nil {
			notes = append(notes, fmt.Sprintf("the transcripts of %s could not be copied: %v", s.Name, err))
			continue
		}
		want[s.Folder] = true
		r := agentrun.Readable{Name: s.Folder, Source: s.ID, Path: path, Partial: partial}
		if mounts != nil {
			mounts.Readable = append(mounts.Readable, runtime.ReadableMount{Host: path, Name: s.Folder})
			r.Path = runtime.ContainerReadable + "/" + s.Folder
		}
		list = append(list, r)
	}
	a.pruneReadable(ag.ID, want)
	if err := agentrun.WriteReadable(agentDir, list, mode); err != nil {
		return notes, err
	}
	return notes, nil
}

// pruneReadable deletes copies of sources that are no longer granted.
func (a *App) pruneReadable(readerID string, keep map[string]bool) {
	d, err := safefs.Open(a.readableRoot(readerID))
	if err != nil {
		return
	}
	defer d.Close()
	names, _, err := d.Names(1000)
	if err != nil {
		return
	}
	for _, n := range names {
		if !keep[n] {
			_ = d.RemoveAll(n)
		}
	}
}

// syncReadable copies the shared transcripts of s into the reader's copy
// folder and returns its host path. Every file is opened without following a
// link, checked on the open descriptor (a plain file, one link, the folder's
// owner), read from that descriptor, checked for content, and written as a
// new file: 0444 for Docker (the container user is not the owner; the bind is
// read-only), 0400 for a local agent. Files already copied with the same size
// are kept; what is gone from the source is removed. Newest first, within the
// count and size limits.
func (a *App) syncReadable(readerID string, s readSrc, docker bool) (path, partial string, err error) {
	src, err := safefs.Open(s.Dir, transcript.DirName)
	if err != nil {
		return "", "", err
	}
	defer src.Close()
	if err := os.MkdirAll(a.readableRoot(readerID), 0o700); err != nil {
		return "", "", err
	}
	dst, err := safefs.OpenCreate(a.WS.LocalPath(), "readable", readerID, s.Folder)
	if err != nil {
		return "", "", err
	}
	defer dst.Close()
	fmode, dmode := os.FileMode(0o400), os.FileMode(0o700)
	if docker {
		fmode, dmode = 0o444, 0o755 // read by the container user, which is not the owner
	}
	if err := dst.Chmod(".", dmode); err != nil {
		return "", "", err
	}
	keep, skipped, more := selectTranscripts(src)
	want := map[string]bool{}
	for _, n := range keep {
		fi, e := src.Lstat(n)
		if e != nil {
			skipped++
			continue
		}
		if old, e := dst.Lstat(n); e == nil && old.Mode().IsRegular() && old.Size() == min(fi.Size(), readableMaxFile) {
			want[n] = true
			continue
		}
		b, _, e := src.ReadOwned(n, readableMaxFile)
		if e != nil || !validTranscriptFile(n, b) {
			skipped++
			continue
		}
		if e := dst.WriteFile(n, b, fmode); e != nil {
			return "", "", e
		}
		want[n] = true
	}
	have, _, _ := dst.Names(readableMaxFiles * 2)
	for _, n := range have {
		if !want[n] {
			_ = dst.RemoveAll(n)
		}
	}
	if skipped > 0 || more {
		partial = fmt.Sprintf("%d files left out (too many or too large, not plain files, or not transcripts)", skipped)
	}
	return filepath.Join(a.readableRoot(readerID), s.Folder), partial, nil
}

// RefreshReadable brings the copies a running agent was told about up to date
// (the host process calls it every few minutes) and removes the copy of a grant
// that was revoked, also from the list the agent reads. A new grant is not
// added: it takes effect at the next start, as said when it is made.
func (a *App) RefreshReadable(agentID string) {
	// one writer of a reader's copy at a time: the refresh, and a revoke
	// deleting it. The grants are read under the lock, so a refresh cannot
	// bring back a copy that was revoked while it waited.
	unlock, err := a.lockWait("readable-"+agentID+".lock", 2*time.Second)
	if err != nil {
		return
	}
	defer unlock()
	a.refreshReadableLocked(agentID)
}

func (a *App) refreshReadableLocked(agentID string) {
	st, err := a.Load()
	if err != nil {
		return
	}
	ag := st.AgentByID(agentID)
	if ag == nil || ag.Managed == nil {
		return
	}
	agentDir := a.WS.LocalPath("agents", ag.ID)
	told := agentrun.ReadReadable(agentDir)
	if len(told) == 0 {
		a.pruneReadable(ag.ID, nil)
		return
	}
	docker := ag.Runtime.Type == "docker"
	byID, byName := map[string]readSrc{}, map[string]readSrc{}
	for _, s := range a.readableFor(st, ag) {
		byID[s.ID], byName[s.Folder] = s, s
	}
	var keepList []agentrun.Readable
	want := map[string]bool{}
	for _, r := range told {
		// the grant decides, matched by the source's id (a rename moves the
		// folder); only a revoked grant removes a copy
		s, ok := byID[r.Source]
		if r.Source == "" {
			s, ok = byName[r.Name]
		}
		if !ok {
			continue
		}
		path, partial, err := a.syncReadable(ag.ID, s, docker)
		if err != nil {
			// keep what the reader has, and say why it was not refreshed
			want[r.Name] = true
			why := err.Error()
			if r.Failing == "" { // one line when it starts failing
				_ = a.WS.Update(func(st *model.State) error {
					st.Log("agentctl", "transcripts.refresh-failed", ag.Name, "the copy of "+s.Name+" was kept: "+why)
					return nil
				})
			}
			r.Failing = why
			keepList = append(keepList, r)
			continue
		}
		if r.Failing != "" { // and one when it recovers
			_ = a.WS.Update(func(st *model.State) error {
				st.Log("agentctl", "transcripts.refresh-recovered", ag.Name, "the copy of "+s.Name+" is refreshed again")
				return nil
			})
		}
		r.Failing = ""
		r.Name, r.Source, r.Path, r.Partial = s.Folder, s.ID, path, partial
		want[r.Name] = true
		keepList = append(keepList, r)
	}
	a.pruneReadable(ag.ID, want)
	if len(keepList) != len(told) || len(told) > 0 {
		mode := os.FileMode(0o600)
		if docker {
			mode = 0o644
		}
		_ = agentrun.WriteReadable(agentDir, keepList, mode)
	}
}

// ReaderNotes describes, for the review and the agent page, how the reader
// sees the transcripts (honest about the local case).
func ReaderNotes(runtimeType string) string {
	if runtimeType == "docker" {
		return "read-only: a copy made by agentctl, bound read-only in the container"
	}
	return "a read-only copy made by agentctl; a local agent runs as you and could open the originals, so this is not a barrier"
}
