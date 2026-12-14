package testutil

import (
	"io"
	"strings"
	"testing"
	"time"
)

func TestCountPOSIXLocksMatchesPidAndInode(t *testing.T) {
	snapshot := strings.Join([]string{
		"1: POSIX ADVISORY WRITE 4242 fe:20:77 0 EOF",
		"2: POSIX ADVISORY READ 4242 fe:20:77 0 1",
		"3: FLOCK ADVISORY WRITE 4242 fe:20:88 0 EOF",
		"4: POSIX ADVISORY WRITE 9999 fe:20:77 0 EOF",
		"5: POSIX ADVISORY WRITE",
		"short",
		"",
	}, "\n")
	if got := countPOSIXLocks(snapshot, 4242, "77"); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
	if got := countPOSIXLocks(snapshot, 4242, "88"); got != 1 {
		t.Fatalf("flock count = %d, want 1", got)
	}
	if got := countPOSIXLocks(snapshot, 1, "77"); got != 0 {
		t.Fatalf("other pid count = %d, want 0", got)
	}
}

type chunkReader struct {
	chunks []string
	i      int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.i >= len(r.chunks) {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[r.i])
	if n < len(r.chunks[r.i]) {
		r.chunks[r.i] = r.chunks[r.i][n:]
		return n, nil
	}
	r.i++
	if r.i >= len(r.chunks) {
		return n, io.EOF
	}
	return n, nil
}

func TestReadUntilEOFKeepsLockPastFirstChunk(t *testing.T) {
	prefix := strings.Repeat("1: POSIX ADVISORY READ 1 00:01:1 0 EOF\n", 40)
	target := "9: POSIX ADVISORY WRITE 42 00:01:77 0 EOF\n"
	raw, err := readUntilEOF(&chunkReader{chunks: []string{prefix, target}})
	if err != nil {
		t.Fatal(err)
	}
	if got := countPOSIXLocks(string(raw), 42, "77"); got != 1 {
		t.Fatalf("count = %d, want the lock from the second chunk", got)
	}
}

func TestWaitForLockCountRetriesUntilSeen(t *testing.T) {
	calls := 0
	start := time.Now()
	n := waitForLockCount(func() int {
		calls++
		if calls < 3 {
			return 0
		}
		return 2
	}, time.Second, time.Millisecond)
	if n != 2 || calls != 3 {
		t.Fatalf("n=%d calls=%d, want 2 after 3 reads", n, calls)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("retry waited %s", time.Since(start))
	}
}

func TestWaitForLockCountReturnsImmediatelyWhenPresent(t *testing.T) {
	calls := 0
	start := time.Now()
	n := waitForLockCount(func() int {
		calls++
		return 4
	}, time.Second, 200*time.Millisecond)
	if n != 4 || calls != 1 {
		t.Fatalf("n=%d calls=%d", n, calls)
	}
	if elapsed := time.Since(start); elapsed > 150*time.Millisecond {
		t.Fatalf("present lock waited %s", elapsed)
	}
}

func TestWaitForLockCountStopsAtDeadline(t *testing.T) {
	start := time.Now()
	n := waitForLockCount(func() int { return 0 }, 40*time.Millisecond, 5*time.Millisecond)
	elapsed := time.Since(start)
	if n != 0 {
		t.Fatalf("n=%d, want 0", n)
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("returned before deadline: %s", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("waited past a short deadline: %s", elapsed)
	}
}
