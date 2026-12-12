package app

import (
	"fmt"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
)

// Interrupt handling for operations that change the cloud.
//
// Cancelling in the middle of an apply would leave a created resource out of
// the state, and the dry-run that recovers a partial binding also needs a live
// context. So instead of cancelling, the first Ctrl-C (or SIGTERM) while such
// an operation runs is held: the operation finishes and records its result,
// loops over several bindings stop before starting the next one (see
// Interrupted), and a second Ctrl-C exits immediately.
var (
	guardMu     sync.Mutex
	guardDepth  int
	guardCh     chan os.Signal
	interrupted atomic.Bool
	exitFn      = os.Exit // replaced in tests
)

var holdEnabled atomic.Bool

// SetInterruptHold turns the hold on or off. The CLI turns it on; it turns it
// off for the TUI, which owns the terminal and gets no SIGINT on ctrl-c. With
// it off (the default) guarded operations do not touch signals.
func SetInterruptHold(on bool) { holdEnabled.Store(on) }

// Interrupted reports whether an interrupt arrived during a guarded
// operation. Loops over bindings check it between items.
func Interrupted() bool { return interrupted.Load() }

// guardInterrupt starts holding interrupts until the returned func is called.
func guardInterrupt() func() {
	if !holdEnabled.Load() {
		return func() {}
	}
	guardMu.Lock()
	defer guardMu.Unlock()
	if guardDepth == 0 {
		interrupted.Store(false) // a stale flag from an earlier operation (TUI)
		guardCh = make(chan os.Signal, 2)
		signal.Notify(guardCh, os.Interrupt, syscall.SIGTERM)
		go watchInterrupts(guardCh)
	}
	guardDepth++
	return func() {
		guardMu.Lock()
		defer guardMu.Unlock()
		guardDepth--
		if guardDepth == 0 {
			signal.Stop(guardCh)
			close(guardCh)
		}
	}
}

func watchInterrupts(ch chan os.Signal) {
	if _, ok := <-ch; !ok {
		return
	}
	interrupted.Store(true)
	fmt.Fprintln(os.Stderr, "\nfinishing the current step so nothing is left unrecorded; press Ctrl-C again to abort")
	if _, ok := <-ch; !ok {
		return
	}
	exitFn(130)
}
