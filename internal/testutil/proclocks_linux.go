//go:build linux

package testutil

import (
	"os"
	"strconv"
	"syscall"
	"time"
)

const (
	posixLockWait  = 2 * time.Second
	posixLockPause = 20 * time.Millisecond
)

// PosixLocksOn reports how many /proc/locks rows list pid as holding a
// lock on path. The table is read until EOF, then reread for up to two
// seconds when the first snapshot shows no matching row.
func PosixLocksOn(pid int, path string) int {
	return waitForLockCount(func() int {
		return posixLocksSnapshot(pid, path)
	}, posixLockWait, posixLockPause)
}

func posixLocksSnapshot(pid int, path string) int {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0
	}
	raw, err := readProcLocks()
	if err != nil {
		return 0
	}
	return countPOSIXLocks(string(raw), pid, strconv.FormatUint(stat.Ino, 10))
}

func readProcLocks() ([]byte, error) {
	f, err := os.Open("/proc/locks")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readUntilEOF(f)
}
