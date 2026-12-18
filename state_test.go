package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestOverridePairingAndAuth(t *testing.T) {
	a := &Book{ID: "a1", Audio: true, autoTitle: "Dune", autoAuthor: "Herbert"}
	e := &Book{ID: "e1", Audio: false, autoTitle: "Dune", autoAuthor: "Herbert"}
	ov := map[string]MetaOverride{"a1": {PairedID: strPtr("")}}
	a.applyOverride(ov["a1"])
	e.applyOverride(MetaOverride{})
	pairBooks([]*Book{a, e}, map[string]*Book{"a1": a, "e1": e}, ov)
	if a.PairedID != "" || e.PairedID != "" {
		t.Fatalf("explicit unpair must block auto-pairing")
	}

	req := httptest.NewRequest(http.MethodPost, "http://192.168.1.10:8765/api/pos/1", nil)
	req.Host = "192.168.1.10:8765"
	req.Header.Set("Origin", "http://evil.example")
	if sameOrigin(req) {
		t.Fatalf("cross-origin must fail")
	}

	mu.Lock()
	state.Config.SyncUser = "reader"
	state.Config.SyncPassHash = hashSyncPass("secret123")
	mu.Unlock()
	ar := httptest.NewRequest(http.MethodGet, "/kosync/users/auth", nil)
	ar.Header.Set("X-Auth-User", "reader")
	ar.Header.Set("X-Auth-Key", md5Hex([]byte("secret123")))
	if !checkKOSyncAuth(ar) {
		t.Fatalf("valid KOSync auth failed")
	}
}

func TestSkinsEngine(t *testing.T) {
	oldRoot := rootDir
	defer func() { rootDir = oldRoot }()
	rootDir = t.TempDir()

	skins := listSkins()
	if len(skins) < 1 {
		t.Fatalf("expected embedded skin(s), got 0")
	}
	localDir := filepath.Join(rootDir, "skins")
	_ = os.MkdirAll(localDir, 0755)
	_ = os.WriteFile(filepath.Join(localDir, "99-custom.css"), []byte("/*\n@name: Custom\n*/\nbody{}"), 0644)
	if len(listSkins()) != len(skins)+1 {
		t.Fatalf("expected local custom skin to be discovered")
	}
	if _, ok := loadSkinCSS("../main"); ok {
		t.Fatalf("path traversal must be rejected")
	}
}
