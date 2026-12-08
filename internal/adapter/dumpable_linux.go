// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: The Pumi Authors

package adapter

import "syscall"

// hideEnvironment makes the adapter's process not dumpable. A process that
// runs as the same user, such as a command of an agent run that runs at the
// same time, can otherwise read the adapter's environment, the token
// included, from /proc/<pid>/environ, or attach to it with ptrace
// (proc(5), PR_SET_DUMPABLE in prctl(2); decision 0513).
func hideEnvironment() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_SET_DUMPABLE, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
