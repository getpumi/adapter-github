// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import (
	"io"
	"strings"
	"syscall"
	"testing"
)

// TestTheAdapterHidesItsEnvironment: Run makes the adapter's process not
// dumpable before it reads anything, so that no other process of the same
// user reads the token from /proc/<pid>/environ.
func TestTheAdapterHidesItsEnvironment(t *testing.T) {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 1, 0); errno != 0 {
		t.Fatal(errno)
	}
	_ = Run(t.Context(), Config{}, strings.NewReader("not an invocation\n"), io.Discard, io.Discard)
	dumpable, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_GET_DUMPABLE, 0, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	if dumpable != 0 {
		t.Errorf("the adapter's process is dumpable (%d), want not, so that its environment is hidden", dumpable)
	}
}
