package app

import (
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
	Name string
	Dir  string // the folder that holds "transcripts"
}

// readableFor resolves the reader's grants: only sources that still exist.
func (a *App) readableFor(st *model.State, reader *model.Agent) []readSrc {
	var out []readSrc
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
		out = append(out, readSrc{Name: name, Dir: a.sourceDir(g)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var transcriptFileRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}\.(jsonl|meta\.json)$`)

// prepareReadable makes the granted transcripts available to a starting agent
// and tells its supervisor where they are (readable.json). Docker: a verified
// folder is bound read-only (mounts.Readable). Local: a read-only copy in the
// agent's own folder. A grant that was revoked leaves nothing: the copy is
// removed and the file lists only what is granted now. Returns notes to show.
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
		if mounts != nil {
			mounts.Readable = append(mounts.Readable, runtime.ReadableMount{Host: filepath.Join(s.Dir, transcript.DirName), Name: s.Name})
			list = append(list, agentrun.Readable{Name: s.Name, Path: runtime.ContainerReadable + "/" + s.Name})
			continue
		}
		path, partial, err := a.syncReadable(agentDir, s)
		if err != nil {
			notes = append(notes, fmt.Sprintf("the transcripts of %s could not be copied: %v", s.Name, err))
			continue
		}
		want[s.Name] = true
		list = append(list, agentrun.Readable{Name: s.Name, Path: path, Partial: partial})
	}
	a.pruneReadable(agentDir, want)
	if err := agentrun.WriteReadable(agentDir, list, mode); err != nil {
		return notes, err
	}
	return notes, nil
}

// pruneReadable deletes copies of sources that are no longer granted.
func (a *App) pruneReadable(agentDir string, keep map[string]bool) {
	d, err := safefs.Open(agentDir, "readable")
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

// syncReadable copies the transcripts of s (regular files with the names the
// recorder makes, newest first, at most readableMaxFiles and readableMaxBytes,
// each at most readableMaxFile) into agentDir/readable/NAME, mode 0400. Files
// already copied with the same size are kept. The source is the old agent's
// folder, which is hostile: every access goes through safefs.
func (a *App) syncReadable(agentDir string, s readSrc) (path, partial string, err error) {
	src, err := safefs.Open(s.Dir, transcript.DirName)
	if err != nil {
		return "", "", err
	}
	defer src.Close()
	dst, err := safefs.OpenCreate(agentDir, "readable", s.Name)
	if err != nil {
		return "", "", err
	}
	defer dst.Close()
	names, more, err := src.Names(readableMaxFiles * 2)
	if err != nil {
		return "", "", err
	}
	var keep []string
	for _, n := range names {
		if transcriptFileRe.MatchString(n) {
			keep = append(keep, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keep)))
	want := map[string]bool{}
	var total int64
	skipped := 0
	for i, n := range keep {
		fi, e := src.Lstat(n)
		if e != nil || !fi.Mode().IsRegular() {
			skipped++
			continue
		}
		if i >= readableMaxFiles || total+min(fi.Size(), readableMaxFile) > readableMaxBytes {
			skipped++
			continue
		}
		want[n] = true
		if old, e := dst.Lstat(n); e == nil && old.Mode().IsRegular() && old.Size() == min(fi.Size(), readableMaxFile) {
			total += old.Size()
			continue
		}
		b, _, e := src.ReadFile(n, readableMaxFile)
		if e != nil {
			skipped++
			delete(want, n)
			continue
		}
		if e := dst.WriteFile(n, b, 0o400); e != nil {
			return "", "", e
		}
		total += int64(len(b))
	}
	// what is no longer in the source (or was never valid) goes
	have, _, _ := dst.Names(readableMaxFiles * 2)
	for _, n := range have {
		if !want[n] {
			_ = dst.RemoveAll(n)
		}
	}
	if skipped > 0 || more {
		partial = fmt.Sprintf("%d files left out (too many, too large, or not plain files)", skipped)
	}
	return filepath.Join(agentDir, "readable", s.Name), partial, nil
}

// ReaderNotes describes, for the review and the agent page, how the reader
// sees the transcripts (honest about the local case).
func ReaderNotes(runtimeType string) string {
	if runtimeType == "docker" {
		return "read-only: the transcripts folder is mounted read-only in the container"
	}
	return "a read-only copy in the agent's own folder; a local agent runs as you and could open the originals, so this is not a barrier"
}
