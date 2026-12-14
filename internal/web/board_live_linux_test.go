//go:build linux

package web

import "github.com/myrrazor/atlas-tasker/internal/testutil"

func posixLocksOn(pid int, path string) int {
	return testutil.PosixLocksOn(pid, path)
}
