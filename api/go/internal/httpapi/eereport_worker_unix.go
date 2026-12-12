//go:build unix

package httpapi

import "syscall"

// eeLimitWorkerMemory hard-caps the worker's address space (Linux enforces it).
func eeLimitWorkerMemory() {
	limit := uint64(2 << 30)
	_ = syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: limit, Max: limit})
}
