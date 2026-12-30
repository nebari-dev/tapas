//go:build linux

package main

import (
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Landlock lets a locked command connect to a socket in a folder it was
// not granted, such as an ssh-agent's; --no-unix-sockets does not, and
// leaves the network and connected pairs.
func TestNoUnixSockets(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	const script = `
import socket, sys
socket.socket(socket.AF_INET); socket.socketpair()
print("net")
socket.socket(socket.AF_UNIX).connect(sys.argv[1])
print("connected")`
	for flag, reached := range map[string]bool{"": true, "--no-unix-sockets": false} {
		args := systemRO()
		if flag != "" {
			args = append(args, flag)
		}
		r := sandbox(t, append(args, "--", python, "-c", script, l.Addr().String())...)
		if !strings.Contains(r.stdout, "net") || strings.Contains(r.stdout, "connected") != reached {
			t.Errorf("%q: %+v; reached the socket, want %v", flag, r, reached)
		}
	}
}
