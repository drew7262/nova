//go:build windows

package mirror

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// killProfileProcesses ends browser processes that were started with the
// given user data dir. Edge can detach from the process chromedp started, and
// a crashed session can leave helpers behind; both would keep the profile
// locked and burn CPU forever.
func killProfileProcesses(userDir string) {
	if userDir == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dir := strings.ReplaceAll(userDir, "'", "''")
	script := "Get-CimInstance Win32_Process -Filter \"Name='msedge.exe' OR Name='chrome.exe'\" | Where-Object { $_.CommandLine -like '*" + dir + "*' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	_ = cmd.Run()
}
