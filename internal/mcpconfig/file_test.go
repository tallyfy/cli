package mcpconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestLoadMissingFile(t *testing.T) {
	proj := t.TempDir()
	f, err := Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	if f == nil || f.MCPServers == nil {
		t.Fatal("missing file must yield an initialized empty File")
	}
	if len(f.MCPServers) != 0 {
		t.Errorf("expected no servers, got %v", f.MCPServers)
	}
	// The initialized map must be usable straight away.
	Add(f, "tallyfy", DefaultTallyfyServer)
	if len(f.MCPServers) != 1 {
		t.Error("Add on freshly loaded empty file failed")
	}
}

func TestSaveLoadRoundtrip(t *testing.T) {
	proj := t.TempDir()
	f := &File{}
	Add(f, "tallyfy", DefaultTallyfyServer)
	Add(f, "local-tools", Server{Type: "stdio", Cmd: "npx", Args: []string{"-y", "my-mcp"}})

	if err := Save(proj, f); err != nil {
		t.Fatal(err)
	}
	path := Path(proj)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("Save did not create %s: %v", path, err)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Error("mcp.json should end with a newline")
	}
	if !strings.Contains(string(raw), `"mcpServers"`) {
		t.Errorf("unexpected file shape:\n%s", raw)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o644 {
			t.Errorf("mcp.json mode = %o, want 0644", perm)
		}
	}

	got, err := Load(proj)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.MCPServers) != 2 {
		t.Fatalf("roundtrip lost servers: %v", got.MCPServers)
	}
	if !reflect.DeepEqual(got.MCPServers["tallyfy"], DefaultTallyfyServer) {
		t.Errorf("tallyfy entry = %+v", got.MCPServers["tallyfy"])
	}
	local := got.MCPServers["local-tools"]
	if local.Type != "stdio" || local.Cmd != "npx" || len(local.Args) != 2 {
		t.Errorf("local-tools entry = %+v", local)
	}
	// No temp litter in .tallyfy.
	entries, err := os.ReadDir(filepath.Join(proj, ".tallyfy"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("expected only mcp.json in .tallyfy, found %d entries", len(entries))
	}
}

func TestSaveCreatesDotTallyfyDir(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "sub") // .tallyfy parent also missing
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Save(proj, &File{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Path(proj)); err != nil {
		t.Fatalf("mcp.json missing: %v", err)
	}
}

func TestSaveNilFile(t *testing.T) {
	if err := Save(t.TempDir(), nil); err == nil {
		t.Fatal("expected error for nil file")
	}
}

func TestLoadInvalidJSON(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, ".tallyfy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(proj), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(proj)
	if err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("expected invalid-JSON error, got %v", err)
	}
}

func TestAddInitializesNilMap(t *testing.T) {
	f := &File{}
	Add(f, "x", Server{Type: "http", URL: "https://x.test"})
	if f.MCPServers["x"].URL != "https://x.test" {
		t.Errorf("Add on nil map failed: %+v", f)
	}
}

func TestRemove(t *testing.T) {
	f := &File{}
	Add(f, "x", Server{Type: "http", URL: "https://x.test"})
	if !Remove(f, "x") {
		t.Error("Remove existing should report true")
	}
	if Remove(f, "x") {
		t.Error("Remove missing should report false")
	}
	if Remove(nil, "x") {
		t.Error("Remove on nil file should report false")
	}
	if Remove(&File{}, "x") {
		t.Error("Remove on nil map should report false")
	}
}

func TestSnippetClaudeCodeHTTP(t *testing.T) {
	got, _, err := Snippet("linux", "claude-code", "tallyfy", DefaultTallyfyServer)
	if err != nil {
		t.Fatal(err)
	}
	want := "claude mcp add --transport http tallyfy https://mcp.tallyfy.com"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSnippetClaudeCodeStdio(t *testing.T) {
	got, _, err := Snippet("linux", "claude-code", "local", Server{Type: "stdio", Cmd: "npx", Args: []string{"-y", "my-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	want := "claude mcp add --transport stdio local -- npx -y my-mcp"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Each value stays one word in a shell, whatever it holds.
func TestSnippetClaudeCodeQuotesValues(t *testing.T) {
	const odd = `https://x.test/; echo "$HOME" 'it' | sh`
	const quoted = `'https://x.test/; echo "$HOME" '\''it'\'' | sh'`
	for _, tc := range []struct {
		name   string
		server Server
		want   string
	}{
		{odd, Server{Type: "http", URL: odd}, "claude mcp add --transport http " + quoted + " " + quoted},
		{odd, Server{Type: "stdio", Cmd: odd, Args: []string{"-y", odd, ""}}, "claude mcp add --transport stdio " + quoted + " -- " + quoted + " -y " + quoted + " ''"},
	} {
		if got, _, err := Snippet("linux", "claude-code", tc.name, tc.server); err != nil || got != tc.want {
			t.Errorf("got  %s (%v)\nwant %s", got, err, tc.want)
		}
	}
}

// The line works in the shells of each system. On Windows that is cmd.exe and
// PowerShell, or Git Bash for a value that those two would change.
func TestSnippetClaudeCodeForEachSystem(t *testing.T) {
	const spaced = `C:\Program Files (x86)\my tool\mcp.exe`
	const posix = `claude mcp add --transport stdio tool -- 'C:\Program Files (x86)\my tool\mcp.exe' `
	for _, tc := range []struct {
		goos, arg, want string
		gitBash         bool
	}{
		{"darwin", "8080", posix + `8080`, false},
		{"linux", "8080", posix + `8080`, false},
		{"windows", `D:\data`, `claude mcp add --transport stdio tool "--" "C:\Program Files (x86)\my tool\mcp.exe" D:\data`, false},
		{"windows", "a,b", `claude mcp add --transport stdio tool "--" "C:\Program Files (x86)\my tool\mcp.exe" "a,b"`, false},
		{"windows", `D:\my data\`, posix + `'D:\my data\'`, true},
		{"windows", `%PATH%`, posix + `'%PATH%'`, true},
		{"windows", `$HOME`, posix + `'$HOME'`, true},
		{"windows", `a" & b`, posix + `'a" & b'`, true},
		{"windows", "a\u201d; b", posix + "'a\u201d; b'", true},
		{"windows", "", posix + `''`, true},
		{"windows", `/c dir & rem`, posix + `'/c dir & rem'`, true},
	} {
		got, note, err := Snippet(tc.goos, "claude-code", "tool", Server{Type: "stdio", Cmd: spaced, Args: []string{tc.arg}})
		if tc.gitBash { // it would turn an argument such as /c into C:/
			tc.want = "MSYS_NO_PATHCONV=1 " + tc.want
		}
		if err != nil || got != tc.want {
			t.Errorf("%s, %q:\n got %s (%v)\nwant %s", tc.goos, tc.arg, got, err, tc.want)
		}
		if gitBash := strings.Contains(note, "Git Bash"); gitBash != tc.gitBash {
			t.Errorf("%s, %q: note = %q, want one about Git Bash: %t", tc.goos, tc.arg, note, tc.gitBash)
		}
	}
}

const wantJSONFragment = `{
  "mcpServers": {
    "tallyfy": {
      "type": "http",
      "url": "https://mcp.tallyfy.com"
    }
  }
}`

func TestSnippetCursor(t *testing.T) {
	got, note, err := Snippet("linux", "cursor", "tallyfy", DefaultTallyfyServer)
	if err != nil || note != "" {
		t.Fatalf("note = %q, err = %v, want none", note, err)
	}
	if got != wantJSONFragment {
		t.Errorf("cursor snippet:\n%s\nwant:\n%s", got, wantJSONFragment)
	}
}

// Claude Desktop takes a server on the web by its address, in its own settings. Its
// config file is for a server that runs on your computer.
func TestSnippetClaudeDesktop(t *testing.T) {
	got, note, err := Snippet("linux", "claude-desktop", "tallyfy", DefaultTallyfyServer)
	if err != nil {
		t.Fatal(err)
	}
	if got != DefaultTallyfyServer.URL || !strings.Contains(note, "connector") {
		t.Errorf("snippet = %q with the note %q, want the address alone and how to add it", got, note)
	}
	got, note, err = Snippet("linux", "claude-desktop", "local", Server{Type: "stdio", Cmd: "npx"})
	if err != nil || note != "" || !strings.Contains(got, `"command": "npx"`) {
		t.Errorf("stdio snippet = %q with the note %q (%v), want a config block", got, note, err)
	}
}

// An entry written by hand can leave the type out. One with a command runs on the
// computer, and one with an address is on the web.
func TestSnippetWithoutAType(t *testing.T) {
	local, web := Server{Cmd: "npx", Args: []string{"my-mcp"}}, Server{URL: "https://x.test"}
	for _, client := range SupportedClients {
		for _, pair := range [][2]Server{
			{local, {Type: "stdio", Cmd: local.Cmd, Args: local.Args}},
			{web, {Type: "http", URL: web.URL}},
		} {
			got, gotNote, err := Snippet("linux", client, "x", pair[0])
			want, wantNote, _ := Snippet("linux", client, "x", pair[1])
			if err != nil || got != want || gotNote != wantNote {
				t.Errorf("%s, %+v: snippet = %q with the note %q (%v), want the same as with its type: %q with %q", client, pair[0], got, gotNote, err, want, wantNote)
			}
		}
	}
	if got, note, _ := Snippet("linux", "claude-desktop", "x", local); !strings.Contains(got, `"command": "npx"`) || note != "" {
		t.Errorf("Claude Desktop, a server with a command: %q with the note %q, want a config block", got, note)
	}
}

func TestSnippetStdioOmitsURL(t *testing.T) {
	got, _, err := Snippet("linux", "cursor", "local", Server{Type: "stdio", Cmd: "npx", Args: []string{"-y", "my-mcp"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, `"url"`) {
		t.Errorf("stdio snippet must omit url:\n%s", got)
	}
	for _, want := range []string{`"command": "npx"`, `"args"`} {
		if !strings.Contains(got, want) {
			t.Errorf("stdio snippet missing %s:\n%s", want, got)
		}
	}
}

func TestSnippetUnknownClient(t *testing.T) {
	_, _, err := Snippet("linux", "vscode", "tallyfy", DefaultTallyfyServer)
	if err == nil {
		t.Fatal("expected error for unknown client")
	}
	for _, c := range SupportedClients {
		if !strings.Contains(err.Error(), c) {
			t.Errorf("error should list %q: %v", c, err)
		}
	}
}
