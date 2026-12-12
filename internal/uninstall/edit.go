package uninstall

import (
	"os"
	"slices"
	"strings"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/integrations/adapter/host"
)

func stripMarkedBlock(body, begin, end string) (string, bool, error) {
	if !allowedMarkerPair(begin, end) {
		return body, false, apperr.New(apperr.CodeConflict, "refusing unknown managed-block markers")
	}
	start := strings.Index(body, begin)
	if start < 0 {
		return body, false, nil
	}
	stop := strings.Index(body[start:], end)
	if stop < 0 {
		return body, false, apperr.New(apperr.CodeConflict, "managed block is missing its end marker")
	}
	stop = start + stop + len(end)
	return body[:start] + body[stop:], true, nil
}

func atlasJSONEntry(raw []byte, key, binary string, args []string) (bool, error) {
	return atlasClientEntry(raw, key, binary, args, false)
}

func atlasTOMLEntry(raw []byte, key, binary string, args []string) (bool, error) {
	return atlasClientEntry(raw, key, binary, args, true)
}

func atlasClientEntry(raw []byte, key, binary string, args []string, toml bool) (bool, error) {
	inspect := host.InspectJSONServer
	if toml {
		inspect = host.InspectTOMLServer
	}
	entry, parsed, present, usable := inspect(raw, key)
	if !parsed {
		return false, apperr.New(apperr.CodeConflict, "malformed client configuration")
	}
	if !present {
		return false, nil
	}
	if !usable || !host.ManagedServerFields(entry, toml) || entry.Command != binary || !slices.Equal(entry.Args, args) {
		return false, apperr.New(apperr.CodeConflict, "MCP entry does not match the recorded Atlas registration")
	}
	// Discovery may see a global entry without a manifest. Only known
	// invocations (including the legacy short form) are ours to remove.
	if key == canonicalGlobalKey && !slices.Equal(args, []string{"mcp", "serve", "--global"}) &&
		!slices.Equal(args, []string{"mcp", "serve", "--global", "--tool-profile", "workflow"}) &&
		!slices.Equal(args, []string{"mcp", "serve", "--global", "--tool-profile", "workflow", "--tool-name-style", "portable"}) {
		return false, apperr.New(apperr.CodeConflict, "custom global MCP invocation")
	}
	if toml {
		if _, err := host.RemoveTOMLServer(raw, key); err != nil {
			return false, err
		}
	}
	return true, nil
}

func removeJSONEntry(path, key, binary string, args []string) (bool, error) {
	if err := requireOwnedRegularPath(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	owned, err := atlasJSONEntry(raw, key, binary, args)
	if err != nil || !owned {
		return false, err
	}
	next, err := host.RemoveJSONServer(raw, key)
	if err != nil {
		return false, err
	}
	if err := writeReplacingRegularFile(path, append(trimNL(next), '\n')); err != nil {
		return false, err
	}
	return true, nil
}

func removeTOMLEntry(path, key, binary string, args []string) (bool, error) {
	if err := requireOwnedRegularPath(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	owned, err := atlasTOMLEntry(raw, key, binary, args)
	if err != nil || !owned {
		return false, err
	}
	next, err := host.RemoveTOMLServer(raw, key)
	if err != nil {
		return false, err
	}
	if err := writeReplacingRegularFile(path, next); err != nil {
		return false, err
	}
	return true, nil
}

func removeMarkdownBlock(path, marker string) (bool, error) {
	if err := requireOwnedRegularPath(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	begin := markerBegin(marker)
	end := markerEnd(begin)
	next, changed, err := stripMarkedBlock(string(raw), begin, end)
	if err != nil || !changed {
		return false, err
	}
	if err := writeReplacingRegularFile(path, []byte(next)); err != nil {
		return false, err
	}
	return true, nil
}

func writeReplacingRegularFile(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return apperr.New(apperr.CodeConflict, "refusing to write through a symlink")
	}
	if info.IsDir() {
		return apperr.New(apperr.CodeConflict, "refusing to overwrite a directory")
	}
	tmp := path + ".atlas-uninstall-tmp"
	if err := os.WriteFile(tmp, data, info.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func tomlStringSlice(v any) []string {
	switch items := v.(type) {
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			s, _ := item.(string)
			out = append(out, s)
		}
		return out
	case []string:
		return items
	default:
		return nil
	}
}

func trimNL(raw []byte) []byte {
	return []byte(strings.TrimRight(string(raw), "\n"))
}
