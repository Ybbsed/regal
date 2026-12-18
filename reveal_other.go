//go:build !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func revealInExplorer(targetPath string) error {
	abs, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		abs = filepath.Clean(targetPath)
	}
	if _, err := os.Stat(abs); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "-R", abs).Start()
	}
	return exec.Command("xdg-open", filepath.Dir(abs)).Start()
}
