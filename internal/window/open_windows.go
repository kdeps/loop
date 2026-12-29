//go:build windows

package window

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

// OpenWindow opens url in a window with no address bar, with Edge or Chrome,
// or in the browser of the user when it finds neither.
func OpenWindow(url string) error {
	for _, browser := range appBrowsers() {
		if _, err := os.Stat(browser); err == nil {
			return exec.Command(browser, "--app="+url, "--new-window", "--window-size=1100,800").Start()
		}
	}
	return hidden(exec.Command("rundll32", "url.dll,FileProtocolHandler", url)).Start()
}

func appBrowsers() []string {
	var found []string
	for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
		if root == "" {
			continue
		}
		found = append(found,
			filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"))
	}
	return found
}

// browseFolder shows the folder dialog of Windows and gives the choice.
func browseFolder(ctx context.Context) (string, error) {
	script := "Add-Type -AssemblyName System.Windows.Forms; " +
		"$d = New-Object System.Windows.Forms.FolderBrowserDialog; " +
		"$d.Description = 'Choose the folder that loop works on'; " +
		"if ($d.ShowDialog() -eq 'OK') { [Console]::Out.Write($d.SelectedPath) }"
	out, err := hidden(exec.CommandContext(ctx, "powershell", "-NoProfile", "-STA", "-Command", script)).Output()
	if err != nil {
		return "", errors.New("The folder dialog did not open. Type the path of the folder.")
	}
	return strings.TrimSpace(string(out)), nil
}
