package shell

import (
	"context"
	"runtime"
	"testing"
)

func TestCommandEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command line below is for a POSIX shell")
	}
	t.Setenv("FROM_CLI", "cli")
	t.Setenv("FROM_BOTH", "cli")
	env := map[string]string{"FROM_BOTH": "settings", "NoDefaultCurrentDirectoryInExePath": ""}
	line := `echo "$FROM_CLI $FROM_BOTH $NoDefaultCurrentDirectoryInExePath"`
	out, err := Command(context.Background(), line, env).Output()
	if want := "cli settings 1\n"; err != nil || string(out) != want {
		t.Errorf("output = %q (%v), want %q", out, err, want)
	}
}
