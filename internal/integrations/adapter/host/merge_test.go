package host

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/integrations/adapter"
	"github.com/myrrazor/atlas-tasker/internal/mcp/testhost"
)

func TestMergeServerRejectsInvalidDocumentsAndPreservesPrecision(t *testing.T) {
	entry := adapter.StandardServerEntry{Type: "stdio", Command: "tracker", Args: []string{"mcp", "serve"}}
	for _, invalid := range []string{"null", `{"mcpServers":null}`} {
		if _, err := MergeJSONServer([]byte(invalid), "atlas-tasker", entry); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	body := []byte(`{"mcpServers":{"atlas-tasker":{"command":"tracker","counter":9007199254740993}}}`)
	merged, err := MergeJSONServer(body, "atlas-tasker", entry)
	if err != nil || !strings.Contains(string(merged), "9007199254740993") {
		t.Fatalf("lost custom field: %s, err %v", merged, err)
	}
	if _, err := MergeTOMLServer([]byte("mcp_servers = {}\n"), "atlas-tasker", []TOMLField{{Key: "command", Value: "tracker"}}); err == nil {
		t.Fatal("accepted a new subtable for an inline TOML table")
	}
}

func TestMergeJSONPreservesUnrelatedAndRejectsDuplicates(t *testing.T) {
	existing := []byte(`{
  "mcpServers": {
    "other": {"type": "stdio", "command": "/usr/bin/other", "args": []}
  },
  "note": "keep"
}
`)
	entry := adapter.StandardServerEntry{Type: "stdio", Command: "/usr/local/bin/tracker", Args: []string{"mcp", "serve"}}
	merged, err := MergeJSONServer(existing, "atlas-aaaaaaaaaaaa", entry)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(merged), `"other"`) || !strings.Contains(string(merged), `"atlas-aaaaaaaaaaaa"`) || !strings.Contains(string(merged), `"note"`) {
		t.Fatalf("lost unrelated keys:\n%s", merged)
	}
	dup := []byte(`{"mcpServers":{"a":{},"a":{}}}`)
	if err := testhost.RejectDuplicateJSONKeys(dup); err == nil {
		t.Fatal("expected duplicate key error")
	}
}

func TestMergeTOMLPreservesComments(t *testing.T) {
	existing := []byte("# keep me\n[other]\nvalue = 1\n")
	required := false
	merged, err := MergeTOMLServer(existing, "atlas-aaaaaaaaaaaa", []TOMLField{
		{Key: "command", Value: "/usr/local/bin/tracker"},
		{Key: "args", Array: []string{"mcp", "serve"}},
		{Key: "required", Bool: &required},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(merged), "# keep me") || !strings.Contains(string(merged), "[other]") {
		t.Fatalf("lost comments/tables:\n%s", merged)
	}
	if _, err := MergeTOMLServer([]byte("[[[not toml"), "atlas-aaaaaaaaaaaa", nil); err == nil {
		t.Fatal("expected malformed TOML error")
	}
	removed, err := RemoveTOMLServer(merged, "atlas-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(removed), "atlas-aaaaaaaaaaaa") {
		t.Fatalf("table not removed:\n%s", removed)
	}
	if !strings.Contains(string(removed), "# keep me") {
		t.Fatal("comment removed with table")
	}
}

func TestManagedServerFieldsAllowsGrokEnabledDefault(t *testing.T) {
	base := "[mcp_servers.atlas-tasker]\ncommand = \"/usr/local/bin/tracker\"\nargs = [\"mcp\", \"serve\", \"--global\", \"--tool-profile\", \"workflow\", \"--tool-name-style\", \"portable\"]\n"
	grok := []byte(base + "enabled = true\n")
	entry, parsed, present, usable := InspectTOMLServer(grok, "atlas-tasker")
	if !parsed || !present || !usable || !ManagedServerFields(entry, true) {
		t.Fatalf("grok enabled=true should be managed: parsed=%v present=%v usable=%v keys=%v", parsed, present, usable, entry.ForeignKeys())
	}
	codex := []byte(base + "required = false\n")
	entry, _, _, usable = InspectTOMLServer(codex, "atlas-tasker")
	if !usable || !ManagedServerFields(entry, true) {
		t.Fatal("codex required=false should stay managed")
	}
	both := []byte(base + "required = false\nenabled = true\n")
	entry, _, _, usable = InspectTOMLServer(both, "atlas-tasker")
	if !usable || !ManagedServerFields(entry, true) {
		t.Fatal("required=false with enabled=true should stay managed")
	}
	for _, extra := range []string{
		"enabled = false\n",
		"cwd = \"/tmp/custom\"\n",
		"url = \"https://example.invalid\"\n",
		"custom = \"user\"\n",
		"\n[mcp_servers.atlas-tasker.env]\nMODE = \"personal\"\n",
	} {
		entry, parsed, present, usable = InspectTOMLServer([]byte(base+extra), "atlas-tasker")
		if !parsed || !present || ManagedServerFields(entry, true) {
			t.Fatalf("accepted customization %q: parsed=%v present=%v usable=%v keys=%v", extra, parsed, present, usable, entry.ForeignKeys())
		}
	}
	var jsonEntry adapter.StandardServerEntry
	if err := json.Unmarshal([]byte(`{"type":"stdio","command":"tracker","args":["mcp","serve"],"enabled":true}`), &jsonEntry); err != nil {
		t.Fatal(err)
	}
	if ManagedServerFields(jsonEntry, false) {
		t.Fatal("json enabled=true must stay unmanaged")
	}
}
