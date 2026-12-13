//go:build linux

package testutil

import (
	"os"
	"syscall"
	"testing"
)

func TestPosixLocksOnSeesHeldLock(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "proc-lock-")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &syscall.Flock_t{
		Type:   syscall.F_WRLCK,
		Whence: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if n := PosixLocksOn(os.Getpid(), f.Name()); n == 0 {
		t.Fatal("held POSIX lock was missing from /proc/locks")
	}
}
