//go:build !windows

package app

import (
	"syscall"
	"testing"
	"time"
)

func TestInterruptIsHeldThenSecondExits(t *testing.T) {
	interrupted.Store(false)
	SetInterruptHold(true)
	t.Cleanup(func() { SetInterruptHold(false) })
	exited := make(chan int, 1)
	old := exitFn
	exitFn = func(c int) { exited <- c }
	t.Cleanup(func() { exitFn = old; interrupted.Store(false) })

	release := guardInterrupt()
	defer release()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !Interrupted() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !Interrupted() {
		t.Fatal("first Ctrl-C was not noticed (and the test process survived)")
	}
	select {
	case c := <-exited:
		t.Fatalf("exited on first Ctrl-C with %d", c)
	default:
	}
	_ = syscall.Kill(syscall.Getpid(), syscall.SIGINT)
	select {
	case c := <-exited:
		if c != 130 {
			t.Fatalf("exit code %d", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second Ctrl-C did not exit")
	}
}
