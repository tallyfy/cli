package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tallyfy/cli/internal/config"
	"github.com/tallyfy/cli/internal/mcpconfig"
)

// The root of a drive never counts as a project, and its .tallyfy/mcp.json is
// still not the user's own. A temporary folder stands in for the root: the
// settings name no project, and the working folder is not the home folder.
func TestSnippetNeedsTrustOutsideTheHomeFolder(t *testing.T) {
	dir := t.TempDir()
	file := &mcpconfig.File{MCPServers: map[string]mcpconfig.Server{"tool": {Type: "http", URL: "https://tool.example"}}}
	if err := mcpconfig.Save(dir, file); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cfg := &config.Resolved{}

	t.Setenv("HOME", filepath.Join(dir, "home"))
	snippet, _, err := mcpSnippet(cfg, "cursor", "tool")
	if msg := wantUsageError(t, err).Msg; snippet != "" || !strings.Contains(msg, "a folder of its own") || strings.Contains(msg, "tallyfy trust") {
		t.Errorf("not in the home folder: %q, %q, want nothing and an error that says what works here", snippet, msg)
	}

	t.Setenv("HOME", dir)
	snippet, _, err = mcpSnippet(cfg, "cursor", "tool")
	if err != nil || !strings.Contains(snippet, "https://tool.example") {
		t.Errorf("in the home folder: %q, %v, want the user's own server", snippet, err)
	}
}
