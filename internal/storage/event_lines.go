package storage

import (
	"bufio"
	"io"
	"iter"
)

// EventLines reads complete JSONL records, including the final record if it
// has no newline. Events can contain full ticket snapshots, so the default
// 64 KiB bufio.Scanner token limit is too small for existing workspaces.
func EventLines(r io.Reader) iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		reader := bufio.NewReader(r)
		for {
			line, err := reader.ReadBytes('\n')
			if err != nil && err != io.EOF {
				yield(nil, err)
				return
			}
			if len(line) > 0 && !yield(line, nil) {
				return
			}
			if err == io.EOF {
				return
			}
		}
	}
}
