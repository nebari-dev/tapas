package main

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// native is this program's architecture, as a system call reports its own.
var native = map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}

// x32 marks the calls of amd64's second set of system calls, which reach
// the same kernel by other numbers.
const x32 = 0x40000000

// refuseUnixSockets has the kernel refuse this thread, and what it starts,
// every new unix socket, and what could make one unseen: another
// architecture's calls and io_uring. A pair of connected ones (socketpair)
// reaches no one else and is left. no_new_privs is set already (restrict).
func refuseUnixSockets() error {
	arch, ok := native[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("--no-unix-sockets is not made for %s; not running the command", runtime.GOARCH)
	}
	// struct seccomp_data: the call's number at 0, its architecture at 4,
	// its first argument at 16 (little endian, as both architectures are).
	load := func(at uint32) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: at}
	}
	jump := func(op uint16, k uint32, yes, no uint8) unix.SockFilter {
		return unix.SockFilter{Code: unix.BPF_JMP | op | unix.BPF_K, Jt: yes, Jf: no, K: k}
	}
	ret := func(k uint32) unix.SockFilter { return unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: k} }
	program := []unix.SockFilter{
		load(4),
		jump(unix.BPF_JEQ, arch, 0, 6),
		load(0),
		jump(unix.BPF_JGE, x32, 4, 0),
		jump(unix.BPF_JEQ, unix.SYS_IO_URING_SETUP, 3, 0),
		jump(unix.BPF_JEQ, unix.SYS_SOCKET, 0, 3),
		load(16),
		jump(unix.BPF_JEQ, unix.AF_UNIX, 0, 1),
		ret(unix.SECCOMP_RET_ERRNO | uint32(unix.EACCES)),
		ret(unix.SECCOMP_RET_ALLOW),
	}
	prog := unix.SockFprog{Len: uint16(len(program)), Filter: &program[0]}
	if err := unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0); err != nil {
		return fmt.Errorf("refusing unix sockets: %w; not running the command", err)
	}
	return nil
}
