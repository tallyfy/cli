// Package shell starts the command lines that settings name: hooks and
// auth.apiKeyHelper.
package shell

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
)

// Command returns line as a command for the platform shell: /bin/sh -c on unix,
// cmd /C on Windows. Its environment is the CLI's own, then env, which wins.
func Command(ctx context.Context, line string, env map[string]string) *exec.Cmd {
	name, flag := "/bin/sh", "-c"
	if runtime.GOOS == "windows" {
		name, flag = "cmd", "/C"
	}
	cmd := exec.CommandContext(ctx, name, flag, line) //nolint:gosec // G204: runs a command line that the user configured, by design (spec §6.4, §6.7)
	cmd.Env = os.Environ()
	for _, k := range slices.Sorted(maps.Keys(env)) {
		cmd.Env = append(cmd.Env, k+"="+env[k])
	}
	// cmd.exe looks for a program in the current folder before PATH, unless this
	// variable is there. Microsoft documents it with the Windows function
	// NeedCurrentDirectoryForExePath.
	cmd.Env = append(cmd.Env, "NoDefaultCurrentDirectoryInExePath=1")
	return cmd
}
