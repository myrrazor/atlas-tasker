package testutil

import (
	"io"
	"strconv"
	"strings"
	"time"
)

const procLocksChunk = 64 * 1024

// readUntilEOF reads r until EOF. /proc/locks is a seq_file: the kernel
// resumes at a record index between read chunks, so rows can be skipped
// while the lock table changes. os.ReadFile already read until EOF. The
// bounded ~2-second retry in the probe is what fixes the flake.
func readUntilEOF(r io.Reader) ([]byte, error) {
	buf := make([]byte, 0, procLocksChunk)
	tmp := make([]byte, procLocksChunk)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return nil, err
		}
		if n == 0 {
			return buf, nil
		}
	}
}

// countPOSIXLocks counts /proc/locks rows whose pid and inode match.
// The inode is the third colon-separated field of major:minor:inode.
func countPOSIXLocks(snapshot string, pid int, inode string) int {
	wantPID := strconv.Itoa(pid)
	n := 0
	for _, line := range strings.Split(snapshot, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[4] != wantPID {
			continue
		}
		parts := strings.Split(fields[5], ":")
		if len(parts) == 3 && parts[2] == inode {
			n++
		}
	}
	return n
}

// waitForLockCount repeats read until it reports a positive count or
// timeout elapses. A held lock can be absent from one snapshot when the
// kernel resumes /proc/locks by record index between chunks, and a lock
// can also show up slightly after the call that took it.
func waitForLockCount(read func() int, timeout, pause time.Duration) int {
	deadline := time.Now().Add(timeout)
	n := read()
	for n == 0 && time.Now().Before(deadline) {
		delay := pause
		if remaining := time.Until(deadline); remaining < delay {
			delay = remaining
		}
		if delay > 0 {
			time.Sleep(delay)
		}
		n = read()
	}
	return n
}
