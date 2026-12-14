//go:build !unix

package chatbridge

import "os/exec"

// ownGroup leaves cmd as it is: its cancel stops the process alone.
func ownGroup(*exec.Cmd) {}
