//go:build linux

package sqlite

import (
	"os"

	"github.com/myrrazor/atlas-tasker/internal/testutil"
)

func countFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(entries)
}

func posixLocksOn(pid int, path string) int {
	return testutil.PosixLocksOn(pid, path)
}
