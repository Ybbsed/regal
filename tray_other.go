//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

func setupLogFile(root string) func() { return func() {} }
func logBannerf(format string, a ...any) { fmt.Printf(format, a...) }
func showFatalError(msg string) { fmt.Fprintf(os.Stderr, "\nFEHLER: %s\n", msg) }

func openAppWindow(port int) {
	u := fmt.Sprintf("http://localhost:%d", port)
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", u).Start()
		return
	}
	_ = exec.Command("xdg-open", u).Start()
}

func runTray(ctx context.Context, port int, onQuit func()) { <-ctx.Done() }
