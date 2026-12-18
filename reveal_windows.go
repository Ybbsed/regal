//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	dllOle32                  = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx        = dllOle32.NewProc("CoInitializeEx")
	procCoUninitialize        = dllOle32.NewProc("CoUninitialize")
	procILCreateFromPathW     = dllShell32.NewProc("ILCreateFromPathW")
	procSHOpenFolderAndSelect = dllShell32.NewProc("SHOpenFolderAndSelectItems")
	procILFree                = dllShell32.NewProc("ILFree")
)

// revealInExplorer oeffnet den Zielordner im Windows-Explorer und markiert exakt
// die uebergebene Datei per Win32-PIDL (funktioniert auch bei Leerzeichen, Kommas und Umlauten).
func revealInExplorer(targetPath string) error {
	abs, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		abs = filepath.Clean(targetPath)
	}
	if _, err := os.Stat(abs); err != nil {
		dir := filepath.Dir(abs)
		if _, derr := os.Stat(dir); derr != nil {
			return err
		}
		abs = dir
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hrInit, _, _ := procCoInitializeEx.Call(0, 0x2)
	if hrInit == 0 || hrInit == 1 {
		defer procCoUninitialize.Call()
	}

	pUTF16, err := syscall.UTF16PtrFromString(abs)
	if err == nil {
		pidl, _, _ := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(pUTF16)))
		if pidl != 0 {
			defer procILFree.Call(pidl)
			hr, _, _ := procSHOpenFolderAndSelect.Call(pidl, 0, 0, 0)
			if hr == 0 {
				return nil
			}
		}
	}

	return exec.Command("explorer.exe", "/select,", abs).Start()
}
