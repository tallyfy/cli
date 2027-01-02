package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

// With --no-input at a terminal nobody is asked for a token, so login ends at once
// and says how to pass one.
func TestLoginWithoutInputAtATerminal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	typing, keyboard, err := os.Pipe() // nobody types, so a read waits for ever
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldTerminal, oldErr := os.Stdin, stdinIsTerminal, Stderr
	os.Stdin, stdinIsTerminal = typing, func() bool { return true }
	t.Cleanup(func() {
		_ = keyboard.Close()
		os.Stdin, stdinIsTerminal, Stderr = oldIn, oldTerminal, oldErr
	})
	var messages bytes.Buffer
	Stderr = &messages

	done := make(chan error, 1)
	go func() {
		root := NewRootCmd()
		root.SetArgs([]string{"login", "--no-input", "--base-url", "http://127.0.0.1:9"})
		done <- root.Execute()
	}()
	select {
	case err := <-done:
		ue := wantUsageError(t, err)
		for _, want := range []string{"--no-input", "--stdin", "TALLYFY_API_TOKEN"} {
			if !strings.Contains(ue.Msg, want) {
				t.Errorf("the error %q does not name %s", ue.Msg, want)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("login waits for a token that nobody is asked for")
	}
}
