package agentrun

import "syscall"

func syscallSetDumpable(v uintptr) { syscall.Syscall(syscall.SYS_PRCTL, prSetDumpable, v, 0) }
