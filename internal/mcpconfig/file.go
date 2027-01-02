package mcpconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// SupportedClients are the snippet targets accepted by Snippet.
var SupportedClients = []string{"claude-code", "claude-desktop", "cursor"}

// Path returns the mcp.json location for a project directory.
func Path(projectDir string) string {
	return filepath.Join(projectDir, ".tallyfy", "mcp.json")
}

// Load reads <projectDir>/.tallyfy/mcp.json. A missing file yields an empty
// File with an initialized MCPServers map; invalid JSON is an error.
func Load(projectDir string) (*File, error) {
	f := &File{MCPServers: map[string]Server{}}
	data, err := os.ReadFile(Path(projectDir))
	if err != nil {
		if os.IsNotExist(err) {
			return f, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, f); err != nil {
		return nil, fmt.Errorf("%s: invalid JSON: %w", Path(projectDir), err)
	}
	if f.MCPServers == nil {
		f.MCPServers = map[string]Server{}
	}
	return f, nil
}

// Save writes mcp.json atomically (temp file + rename, mode 0644), creating
// the .tallyfy directory when needed.
func Save(projectDir string, f *File) error {
	if f == nil {
		return errors.New("mcpconfig: nil file")
	}
	if f.MCPServers == nil {
		f.MCPServers = map[string]Server{}
	}
	dir := filepath.Join(projectDir, ".tallyfy")
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: .tallyfy holds non-secret project config; mcp.json is written 0644, so 0755 is the intended, conventional project-dir mode
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".mcp-*.json.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, Path(projectDir)); err != nil {
		cleanup()
		return err
	}
	return nil
}

// Add registers (or replaces) a server entry.
func Add(f *File, name string, s Server) {
	if f.MCPServers == nil {
		f.MCPServers = map[string]Server{}
	}
	f.MCPServers[name] = s
}

// Remove deletes a server entry, reporting whether it existed.
func Remove(f *File, name string) bool {
	if f == nil || f.MCPServers == nil {
		return false
	}
	if _, ok := f.MCPServers[name]; !ok {
		return false
	}
	delete(f.MCPServers, name)
	return true
}

// Snippet renders a ready-to-paste registration for a given MCP client:
//
//   - "claude-code": a `claude mcp add` one-liner, with every value quoted for
//     the shells of goos (a runtime.GOOS value)
//   - "cursor": a pretty {"mcpServers": {...}} JSON fragment
//   - "claude-desktop": the same for a server that runs on the computer. One on
//     the web is added by its address inside Claude, so there it is the address
//
// The note is for the user, and "" when there is nothing to say. Unknown clients
// are an error listing the supported ones.
func Snippet(goos, client, name string, s Server) (snippet, note string, err error) {
	if s.Type == "" { // a hand-written entry can leave it out
		s.Type = "http"
		if s.Cmd != "" {
			s.Type = "stdio"
		}
	}
	switch client {
	case "claude-code":
		if s.Type == "stdio" {
			snippet, note = claudeAdd(goos, "stdio", append([]string{name, "--", s.Cmd}, s.Args...))
		} else {
			snippet, note = claudeAdd(goos, "http", []string{name, s.URL})
		}
		return snippet, note, nil
	case "claude-desktop", "cursor":
		if client == "claude-desktop" && s.Type != "stdio" {
			return s.URL, "Claude Desktop takes a server on the web by this address. Open the connectors page in Claude, add a custom connector and paste the address", nil
		}
		fragment := File{MCPServers: map[string]Server{name: s}}
		data, err := json.MarshalIndent(fragment, "", "  ")
		if err != nil {
			return "", "", err
		}
		return string(data), "", nil
	default:
		return "", "", fmt.Errorf("unsupported MCP client %q (supported: %s)", client, strings.Join(SupportedClients, ", "))
	}
}

// claudeAdd returns the `claude mcp add` line for the shells of goos, with each
// of words quoted. Windows has two shells, cmd.exe and PowerShell, and a line has
// to work in both. When a word has no form that does, the line is for Git Bash,
// and the note says so. MSYS_NO_PATHCONV=1 stops Git Bash from turning a word
// such as /c into a Windows path.
func claudeAdd(goos, transport string, words []string) (line, note string) {
	line, quote := "claude mcp add --transport "+transport, posixQuote
	if goos == "windows" {
		if allWindowsSafe(words) {
			quote = windowsQuote
		} else {
			line = "MSYS_NO_PATHCONV=1 " + line
			note = "run this line in Git Bash. cmd.exe or PowerShell would change one of its values"
		}
	}
	for _, w := range words {
		line += " " + quote(w)
	}
	return line, note
}

var (
	// posixPlain matches a word that means only itself in a POSIX shell.
	posixPlain = regexp.MustCompile(`^[A-Za-z0-9_@+:,./-]+$`)
	// windowsPlain matches a word that means only itself in cmd.exe and in
	// PowerShell. A PowerShell script does not get a -- without quotes.
	windowsPlain = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_:./\\-]*$`)
	// windowsSafe matches a word that both take as it is inside double quotes.
	windowsSafe = regexp.MustCompile(`^[\p{L}\p{N} _@+:;,./\\()=~#?'-]+$`)
)

// allWindowsSafe reports whether windowsQuote can quote every word. A backslash
// at the end of a word would escape the closing quote.
func allWindowsSafe(words []string) bool {
	return !slices.ContainsFunc(words, func(w string) bool {
		return !windowsSafe.MatchString(w) || strings.HasSuffix(w, `\`)
	})
}

// windowsQuote returns a word that is safe on Windows as one word for cmd.exe
// and PowerShell.
func windowsQuote(s string) string {
	if windowsPlain.MatchString(s) {
		return s
	}
	return `"` + s + `"`
}

// posixQuote returns s as one word for a POSIX shell.
func posixQuote(s string) string {
	if posixPlain.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
