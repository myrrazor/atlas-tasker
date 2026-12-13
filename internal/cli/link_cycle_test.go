package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDependencyCycleIsConflictNotBusy(t *testing.T) {
	withTempWorkspace(t)
	must := func(args ...string) {
		t.Helper()
		if out, err := runCLI(t, args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	must("init", "--no-agents", "--no-backup", "--no-open")
	must("project", "create", "APP", "App")
	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "One", "--actor", "human:owner", "--reason", "seed")
	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "Two", "--actor", "human:owner", "--reason", "seed")
	must("ticket", "link", "APP-2", "--blocked-by", "APP-1", "--actor", "human:owner", "--reason", "dependency")

	var stdout, stderr bytes.Buffer
	exit := Execute([]string{"ticket", "link", "APP-1", "--blocked-by", "APP-2", "--actor", "human:owner", "--reason", "cycle", "--json"}, &stdout, &stderr)
	if exit != 4 || stdout.Len() != 0 {
		t.Fatalf("exit %d stdout %q stderr %q", exit, stdout.String(), stderr.String())
	}
	var envelope struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Exit    int    `json:"exit"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode stderr: %v\n%s", err, stderr.String())
	}
	if envelope.OK || envelope.Error.Code != "conflict" || envelope.Error.Exit != 4 {
		t.Fatalf("envelope %+v", envelope.Error)
	}
	if strings.Contains(envelope.Error.Code, "busy") || strings.Contains(strings.ToLower(envelope.Error.Message), "busy") || !strings.Contains(envelope.Error.Message, "cycle") {
		t.Fatalf("message %q", envelope.Error.Message)
	}
}
