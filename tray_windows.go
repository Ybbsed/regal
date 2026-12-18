//go:build windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var (
	dllKernel32 = syscall.NewLazyDLL("kernel32.dll")
	dllUser32   = syscall.NewLazyDLL("user32.dll")
	dllShell32  = syscall.NewLazyDLL("shell32.dll")
)

func winProc(dll *syscall.LazyDLL, name string) *syscall.LazyProc { return dll.NewProc(name) }

type trayWindowClass struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	smallIcon  uintptr
}

type trayIconData struct {
	size        uint32
	window      uintptr
	id          uint32
	flags       uint32
	callbackMsg uint32
	icon        uintptr
	tip         [128]uint16
	state       uint32
	stateMask   uint32
	info        [256]uint16
	version     uint32
	infoTitle   [64]uint16
	infoFlags   uint32
	guid        [16]byte
	balloonIcon uintptr
}

type trayPoint struct{ x, y int32 }

type trayMsg struct {
	window  uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      trayPoint
}

const (
	msgTrayEvent  = 0x8001
	msgRefreshTip = 0x8002
	menuOpenID    = 101
	menuRescanID  = 102
	menuLogID     = 103
	menuExitID    = 109
)

var (
	bannerMu  sync.Mutex
	bannerOut io.Writer = os.Stdout

	trayMu      sync.Mutex
	currentTray *regalTray
)

func hasConsole() bool {
	h, _, _ := winProc(dllKernel32, "GetConsoleWindow").Call()
	return h != 0
}

func setupLogFile(root string) func() {
	f, err := os.OpenFile(filepath.Join(root, "regal.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return func() {}
	}
	bannerMu.Lock()
	if hasConsole() {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
		bannerOut = io.MultiWriter(os.Stdout, f)
	} else {
		log.SetOutput(f)
		bannerOut = f
	}
	bannerMu.Unlock()
	return func() {
		bannerMu.Lock()
		bannerOut = os.Stdout
		bannerMu.Unlock()
		log.SetOutput(os.Stderr)
		_ = f.Close()
	}
}

func logBannerf(format string, a ...any) {
	bannerMu.Lock()
	w := bannerOut
	bannerMu.Unlock()
	_, _ = fmt.Fprintf(w, format, a...)
}

func showFatalError(msg string) {
	if hasConsole() {
		fmt.Fprintf(os.Stderr, "\nFEHLER: %s\n\nEnter drücken zum Beenden ...", msg)
		_, _ = fmt.Scanln()
		return
	}
	titlePtr, _ := syscall.UTF16PtrFromString("Regal – Fehler")
	msgPtr, _ := syscall.UTF16PtrFromString(msg)
	_, _, _ = winProc(dllUser32, "MessageBoxW").Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), 0x10)
}

func runHiddenCmd(args ...string) error {
	cmd := exec.Command("cmd", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

func openAppWindow(port int) {
	u := fmt.Sprintf("http://localhost:%d", port)
	if runHiddenCmd("/c", "start", "", "msedge", "--app="+u) != nil {
		_ = runHiddenCmd("/c", "start", "", u)
	}
}

func openLogFile() {
	p := filepath.Join(rootDir, "regal.log")
	if _, err := os.Stat(p); err == nil {
		_ = runHiddenCmd("/c", "start", "", p)
	}
}

func putUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil || len(dst) == 0 {
		return
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

// buildRegalIconPNG zeichnet das 32x32-Regal-Symbol (dunkle Kachel + drei Buchrücken).
func buildRegalIconPNG() []byte {
	const sz, rad = 32, 7
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	tile := color.NRGBA{0x14, 0x14, 0x18, 0xFF}
	edge := color.NRGBA{0x38, 0x38, 0x42, 0xFF}
	book := color.NRGBA{0xF4, 0xF4, 0xF6, 0xFF}
	tilt := color.NRGBA{0xEA, 0x58, 0x0C, 0xFF}

	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			dx, dy := 0, 0
			if x < rad {
				dx = rad - x
			} else if x >= sz-rad {
				dx = x - (sz - 1 - rad)
			}
			if y < rad {
				dy = rad - y
			} else if y >= sz-rad {
				dy = y - (sz - 1 - rad)
			}
			d2 := dx*dx + dy*dy
			if d2 > rad*rad {
				continue
			}
			if d2 > (rad-1)*(rad-1) || x == 0 || y == 0 || x == sz-1 || y == sz-1 {
				img.SetNRGBA(x, y, edge)
			} else {
				img.SetNRGBA(x, y, tile)
			}
		}
	}
	for y := 7; y <= 24; y++ {
		for x := 7; x <= 11; x++ {
			img.SetNRGBA(x, y, book)
		}
	}
	for y := 9; y <= 24; y++ {
		for x := 13; x <= 17; x++ {
			img.SetNRGBA(x, y, book)
		}
	}
	for y := 8; y <= 24; y++ {
		off := (y - 8) / 5
		for x := 21 - off; x <= 25-off; x++ {
			img.SetNRGBA(x, y, tilt)
		}
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img)
	return out.Bytes()
}

func makeTrayIcon() (uintptr, bool) {
	raw := buildRegalIconPNG()
	if len(raw) > 0 {
		h, _, _ := winProc(dllUser32, "CreateIconFromResourceEx").Call(
			uintptr(unsafe.Pointer(&raw[0])),
			uintptr(len(raw)),
			1, 0x00030000, 32, 32, 0,
		)
		if h != 0 {
			return h, true
		}
	}
	h, _, _ := winProc(dllUser32, "LoadIconW").Call(0, 32512)
	return h, false
}

type regalTray struct {
	win        uintptr
	icon       uintptr
	port       int
	onQuit     func()
	taskbarMsg uint32
	scanning   atomic.Bool
}

func (rt *regalTray) syncIcon(op uintptr) {
	mu.RLock()
	count := len(booksList)
	mu.RUnlock()
	var d trayIconData
	d.size = uint32(unsafe.Sizeof(d))
	d.window = rt.win
	d.id = 1
	d.flags = 0x07 // NIF_MESSAGE | NIF_ICON | NIF_TIP
	d.callbackMsg = msgTrayEvent
	d.icon = rt.icon
	putUTF16(d.tip[:], fmt.Sprintf("Regal (%d Titel) – http://%s:%d", count, localIP(), rt.port))
	_, _, _ = winProc(dllShell32, "Shell_NotifyIconW").Call(op, uintptr(unsafe.Pointer(&d)))
}

func (rt *regalTray) deleteIcon() {
	var d trayIconData
	d.size = uint32(unsafe.Sizeof(d))
	d.window = rt.win
	d.id = 1
	_, _, _ = winProc(dllShell32, "Shell_NotifyIconW").Call(2, uintptr(unsafe.Pointer(&d)))
}

func addMenuEntry(menu uintptr, flags uintptr, id uintptr, label string) {
	if flags == 0x800 {
		_, _, _ = winProc(dllUser32, "AppendMenuW").Call(menu, 0x800, 0, 0)
		return
	}
	p, _ := syscall.UTF16PtrFromString(label)
	_, _, _ = winProc(dllUser32, "AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

func (rt *regalTray) openMenu() {
	menu, _, _ := winProc(dllUser32, "CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer winProc(dllUser32, "DestroyMenu").Call(menu)

	ip := localIP()
	addMenuEntry(menu, 0, menuOpenID, "Regal öffnen")
	if rt.scanning.Load() {
		addMenuEntry(menu, 0x03, menuRescanID, "Scanne Bibliothek …")
	} else {
		addMenuEntry(menu, 0, menuRescanID, "Bibliothek neu scannen")
	}
	addMenuEntry(menu, 0, menuLogID, "Log-Datei öffnen")
	addMenuEntry(menu, 0x800, 0, "")
	addMenuEntry(menu, 0x03, 0, fmt.Sprintf("Handy: http://%s:%d", ip, rt.port))
	addMenuEntry(menu, 0x03, 0, fmt.Sprintf("OPDS:  http://%s:%d/opds", ip, rt.port))
	addMenuEntry(menu, 0x800, 0, "")
	addMenuEntry(menu, 0, menuExitID, "Regal beenden")
	_, _, _ = winProc(dllUser32, "SetMenuDefaultItem").Call(menu, menuOpenID, 0)

	var pt trayPoint
	_, _, _ = winProc(dllUser32, "GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = winProc(dllUser32, "SetForegroundWindow").Call(rt.win)

	cmd, _, _ := winProc(dllUser32, "TrackPopupMenuEx").Call(
		menu, 0x0182, uintptr(pt.x), uintptr(pt.y), rt.win, 0,
	)
	_, _, _ = winProc(dllUser32, "PostMessageW").Call(rt.win, 0, 0, 0)

	switch cmd {
	case menuOpenID:
		go openAppWindow(rt.port)
	case menuRescanID:
		if rt.scanning.CompareAndSwap(false, true) {
			go func() {
				defer rt.scanning.Store(false)
				rescanLibrary()
				_, _, _ = winProc(dllUser32, "PostMessageW").Call(rt.win, msgRefreshTip, 0, 0)
			}()
		}
	case menuLogID:
		go openLogFile()
	case menuExitID:
		rt.onQuit()
	}
}

func handleTrayMessage(win, msg, wParam, lParam uintptr) uintptr {
	trayMu.Lock()
	rt := currentTray
	trayMu.Unlock()

	code := uint32(msg)
	if rt != nil && rt.taskbarMsg != 0 && code == rt.taskbarMsg {
		rt.syncIcon(0)
		return 0
	}

	switch code {
	case msgTrayEvent:
		if rt != nil {
			switch uint32(lParam & 0xFFFF) {
			case 0x0202: // WM_LBUTTONUP
				go openAppWindow(rt.port)
			case 0x0205, 0x007B: // WM_RBUTTONUP / WM_CONTEXTMENU
				rt.openMenu()
			}
		}
		return 0
	case msgRefreshTip:
		if rt != nil {
			rt.syncIcon(1)
		}
		return 0
	case 0x0011: // WM_QUERYENDSESSION
		return 1
	case 0x0016: // WM_ENDSESSION
		if wParam != 0 && rt != nil {
			rt.onQuit()
		}
		return 0
	case 0x0010: // WM_CLOSE
		_, _, _ = winProc(dllUser32, "DestroyWindow").Call(win)
		return 0
	case 0x0002: // WM_DESTROY
		if rt != nil {
			rt.deleteIcon()
		}
		_, _, _ = winProc(dllUser32, "PostQuitMessage").Call(0)
		return 0
	}
	r, _, _ := winProc(dllUser32, "DefWindowProcW").Call(win, msg, wParam, lParam)
	return r
}

func runTray(ctx context.Context, port int, onQuit func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	inst, _, _ := winProc(dllKernel32, "GetModuleHandleW").Call(0)
	clsName, _ := syscall.UTF16PtrFromString("RegalTrayHost")
	title, _ := syscall.UTF16PtrFromString("Regal")

	wc := trayWindowClass{
		size:      uint32(unsafe.Sizeof(trayWindowClass{})),
		wndProc:   syscall.NewCallback(handleTrayMessage),
		instance:  inst,
		className: clsName,
	}
	_, _, _ = winProc(dllUser32, "RegisterClassExW").Call(uintptr(unsafe.Pointer(&wc)))

	win, _, _ := winProc(dllUser32, "CreateWindowExW").Call(
		0, uintptr(unsafe.Pointer(clsName)), uintptr(unsafe.Pointer(title)),
		0, 0, 0, 0, 0, 0, 0, inst, 0,
	)
	if win == 0 {
		return
	}

	icon, ownIcon := makeTrayIcon()
	tbName, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := winProc(dllUser32, "RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(tbName)))

	rt := &regalTray{win: win, icon: icon, port: port, onQuit: onQuit, taskbarMsg: uint32(tbMsg)}
	trayMu.Lock()
	currentTray = rt
	trayMu.Unlock()
	defer func() {
		trayMu.Lock()
		currentTray = nil
		trayMu.Unlock()
		if ownIcon && icon != 0 {
			_, _, _ = winProc(dllUser32, "DestroyIcon").Call(icon)
		}
	}()

	rt.syncIcon(0)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_, _, _ = winProc(dllUser32, "PostMessageW").Call(win, 0x0010, 0, 0)
		case <-done:
		}
	}()

	var m trayMsg
	getMsg := winProc(dllUser32, "GetMessageW")
	transMsg := winProc(dllUser32, "TranslateMessage")
	dispMsg := winProc(dllUser32, "DispatchMessageW")
	for {
		ret, _, _ := getMsg.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = transMsg.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = dispMsg.Call(uintptr(unsafe.Pointer(&m)))
	}
}
