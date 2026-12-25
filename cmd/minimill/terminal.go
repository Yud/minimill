package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// terminalOpener returns how to open a terminal that runs a script, for
// agent sessions: Ghostty if it's installed, otherwise Terminal.
// Elsewhere than macOS, nil: the GUI offers the command to copy.
func terminalOpener() func(script string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return func(script string) error {
		var cmd *exec.Cmd
		if _, err := os.Stat("/Applications/Ghostty.app"); err == nil {
			// -n: a new instance, which respects -e.
			cmd = exec.Command("open", "-na", "/Applications/Ghostty.app", "--args", "-e", script)
		} else {
			// Terminal runs a .command file it's asked to open.
			cmd = exec.Command("open", "-a", "Terminal", script)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("opening a terminal: %v: %s", err, out)
		}
		return nil
	}
}

// folderPicker returns how to ask you for a folder, for adding a project:
// the macOS folder dialog. It returns "" if you cancel. Elsewhere than
// macOS, nil: the GUI asks for a path.
func folderPicker() func(ctx context.Context) (string, error) {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return func(ctx context.Context) (string, error) {
		// System Events brings the dialog to the front, over the browser.
		script := `tell application "System Events"
	activate
	set f to choose folder with prompt "Choose your checkout's folder"
end tell
return POSIX path of f`
		out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput()
		if err != nil {
			if strings.Contains(string(out), "-128") { // User canceled.
				return "", nil
			}
			return "", fmt.Errorf("asking for a folder: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSuffix(strings.TrimSpace(string(out)), "/"), nil
	}
}
