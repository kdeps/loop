//go:build !windows

package window

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
)

// OpenWindow opens url in a window with no address bar when Chrome, Chromium
// or Edge is installed, and in the browser of the user when not.
func OpenWindow(url string) error {
	if runtime.GOOS == "darwin" {
		for _, app := range []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		} {
			if _, err := os.Stat(app); err == nil {
				return exec.Command(app, "--app="+url, "--new-window").Start()
			}
		}
		return exec.Command("open", url).Start()
	}
	for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "microsoft-edge"} {
		if path, err := exec.LookPath(name); err == nil {
			return exec.Command(path, "--app="+url, "--new-window").Start()
		}
	}
	if path, err := exec.LookPath("xdg-open"); err == nil {
		return exec.Command(path, url).Start()
	}
	return errors.New("no browser found")
}

func browseFolder(context.Context) (string, error) {
	return "", errors.New("Type the path of the folder.")
}
