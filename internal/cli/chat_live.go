package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// writerIsTTY reports whether w is a terminal. A variable so tests can fake it.
var writerIsTTY = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// livePrinter shows a reply as it is written, on one line that grows. When
// the final message lands it finishes that line without printing the text
// again. It is only used when output goes to a terminal (otherwise only final
// messages are printed, as before).
type livePrinter struct {
	out    io.Writer
	head   func() string // printed once at the start of the reply ("" for none)
	indent string        // what follows a newline inside the reply
	shown  string        // the part of the reply on screen
	open   bool          // a line is in progress
	cont   bool          // the line was broken by another message; the reply goes on below it
}

// update takes the whole text of the reply so far. Leading space is dropped
// and trailing space is held back, because the final message is trimmed: what
// is printed is then always the start of it.
func (p *livePrinter) update(text string) {
	vis := strings.TrimRight(strings.TrimLeft(text, " \t\r\n"), " \t\r\n")
	if (p.open || p.cont) && !strings.HasPrefix(vis, p.shown) { // the agent started over
		p.abort()
	}
	if vis == "" {
		return
	}
	if !p.open {
		if p.cont {
			fmt.Fprint(p.out, p.indent)
		} else if p.head != nil {
			fmt.Fprint(p.out, p.head())
		}
		p.open = true
	}
	if add := vis[len(p.shown):]; add != "" {
		fmt.Fprint(p.out, strings.ReplaceAll(add, "\n", "\n"+p.indent))
		p.shown = vis
	}
}

// finish ends the line with the final message. It reports whether the
// message is on screen now; if not (nothing was shown, or the final text
// differs from what was) the caller prints it in full.
func (p *livePrinter) finish(final string) bool {
	if !p.open && p.cont && strings.HasPrefix(final, p.shown) {
		if rest := final[len(p.shown):]; rest != "" {
			fmt.Fprintln(p.out, p.indent+strings.ReplaceAll(rest, "\n", "\n"+p.indent))
		}
		p.shown, p.cont = "", false
		return true
	}
	if !p.open {
		p.shown, p.cont = "", false
		return false
	}
	if !strings.HasPrefix(final, p.shown) {
		p.abort()
		return false
	}
	rest := final[len(p.shown):]
	fmt.Fprintln(p.out, strings.ReplaceAll(rest, "\n", "\n"+p.indent))
	p.shown, p.open, p.cont = "", false, false
	return true
}

// breakLine ends the line in progress so another message can be printed; the
// reply goes on below it when more text arrives.
func (p *livePrinter) breakLine() {
	if p.open {
		fmt.Fprintln(p.out)
		p.open, p.cont = false, true
	}
}

// abort ends a line in progress (the reply was dropped or began again).
func (p *livePrinter) abort() {
	if p.open {
		fmt.Fprintln(p.out)
	}
	p.shown, p.open, p.cont = "", false, false
}
