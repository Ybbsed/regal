//go:build windows

package main

import (
	"bytes"
	"image/png"
	"testing"
	"unsafe"
)

func TestTrayStructsAndIcon(t *testing.T) {
	want := uintptr(976)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 956
	}
	if got := unsafe.Sizeof(trayIconData{}); got != want {
		t.Fatalf("sizeof(trayIconData) = %d, want %d", got, want)
	}
	raw := buildRegalIconPNG()
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width != 32 || cfg.Height != 32 {
		t.Fatalf("buildRegalIconPNG invalid: err=%v %dx%d", err, cfg.Width, cfg.Height)
	}
	h, own := makeTrayIcon()
	if h == 0 {
		t.Fatalf("makeTrayIcon returned 0")
	}
	if own {
		_, _, _ = winProc(dllUser32, "DestroyIcon").Call(h)
	}
}
