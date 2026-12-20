package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPIConfigLoopbackAndDirValidation(t *testing.T) {
	tmp := t.TempDir()
	validDir := filepath.Join(tmp, "Lib")
	if err := os.MkdirAll(validDir, 0755); err != nil {
		t.Fatal(err)
	}

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{validDir}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	body, _ := json.Marshal(map[string]any{"folders": []string{validDir}, "syncUser": "regal"})

	// Remote LAN request must be forbidden
	reqLAN := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(body)))
	reqLAN.RemoteAddr = "192.168.1.50:54321"
	rrLAN := httptest.NewRecorder()
	handleAPIConfig(rrLAN, reqLAN)
	if rrLAN.Code != http.StatusForbidden {
		t.Fatalf("LAN /api/config status = %d, want 403", rrLAN.Code)
	}

	// Loopback with nonexistent directory must return 400
	badBody, _ := json.Marshal(map[string]any{"folders": []string{filepath.Join(tmp, "does-not-exist")}, "syncUser": "regal"})
	reqBad := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(badBody)))
	reqBad.RemoteAddr = "127.0.0.1:54321"
	rrBad := httptest.NewRecorder()
	handleAPIConfig(rrBad, reqBad)
	if rrBad.Code != http.StatusBadRequest {
		t.Fatalf("nonexistent folder status = %d, want 400", rrBad.Code)
	}

	// Loopback with valid directory must succeed
	reqOK := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(body)))
	reqOK.RemoteAddr = "127.0.0.1:54321"
	rrOK := httptest.NewRecorder()
	handleAPIConfig(rrOK, reqOK)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("valid loopback /api/config status = %d, want 200", rrOK.Code)
	}
}

func TestCSRFSecFetchSite(t *testing.T) {
	reqCross := httptest.NewRequest(http.MethodPost, "http://localhost:8765/api/rescan", nil)
	reqCross.Host = "localhost:8765"
	reqCross.Header.Set("Sec-Fetch-Site", "cross-site")
	if sameOrigin(reqCross) {
		t.Fatalf("expected Sec-Fetch-Site: cross-site to be rejected")
	}

	reqSame := httptest.NewRequest(http.MethodPost, "http://localhost:8765/api/rescan", nil)
	reqSame.Host = "localhost:8765"
	reqSame.Header.Set("Sec-Fetch-Site", "same-origin")
	reqSame.Header.Set("Origin", "http://localhost:8765")
	if !sameOrigin(reqSame) {
		t.Fatalf("expected same-origin request to pass")
	}
}

func TestHandleFileSecurityHeaders(t *testing.T) {
	tmp := t.TempDir()
	epubPath := filepath.Join(tmp, "book.epub")
	mp3Path := filepath.Join(tmp, "track.mp3")
	_ = os.WriteFile(epubPath, []byte("epub-bytes"), 0644)
	_ = os.WriteFile(mp3Path, []byte("mp3-bytes"), 0644)

	mu.Lock()
	booksMap = map[string]*Book{
		"eb1": {ID: "eb1", Names: []string{"book.epub"}, files: []string{epubPath}},
		"au1": {ID: "au1", Audio: true, Names: []string{"track.mp3"}, files: []string{mp3Path}},
	}
	mu.Unlock()

	reqEB := httptest.NewRequest(http.MethodGet, "/file/eb1/0/book.epub", nil)
	reqEB.SetPathValue("id", "eb1")
	reqEB.SetPathValue("n", "0")
	rrEB := httptest.NewRecorder()
	handleFile(rrEB, reqEB)
	if rrEB.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	if !strings.HasPrefix(rrEB.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("expected attachment disposition for non-audio file, got %q", rrEB.Header().Get("Content-Disposition"))
	}

	reqAU := httptest.NewRequest(http.MethodGet, "/file/au1/0/track.mp3", nil)
	reqAU.SetPathValue("id", "au1")
	reqAU.SetPathValue("n", "0")
	rrAU := httptest.NewRecorder()
	handleFile(rrAU, reqAU)
	if rrAU.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header for audio")
	}
	if rrAU.Header().Get("Content-Disposition") != "" {
		t.Fatalf("expected inline audio without ?dl, got %q", rrAU.Header().Get("Content-Disposition"))
	}
}

func TestIsSafeArchiveEntry(t *testing.T) {
	for _, bad := range []string{"", "-v", "@filelist", "../secret.jpg", `a\..\b.jpg`, "bad\nname.jpg"} {
		if isSafeArchiveEntry(bad) {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
	for _, good := range []string{"001.jpg", "Vol 01/cover.png", `Ch1\page_01.webp`} {
		if !isSafeArchiveEntry(good) {
			t.Fatalf("expected %q to be allowed", good)
		}
	}
}

func TestCoverRedirectValidation(t *testing.T) {
	badURL, _ := url.Parse("http://127.0.0.1:8765/api/state")
	if err := coverHTTP.CheckRedirect(&http.Request{URL: badURL}, []*http.Request{{}}); err == nil {
		t.Fatalf("expected redirect to loopback to be rejected")
	}
	goodURL, _ := url.Parse("https://ia800100.us.archive.org/book_cover.jpg")
	if err := coverHTTP.CheckRedirect(&http.Request{URL: goodURL}, []*http.Request{{}}); err != nil {
		t.Fatalf("expected redirect to archive.org to be allowed, got %v", err)
	}
}

func TestLookupApplyPartialUpdateAndCopyOnWrite(t *testing.T) {
	tmp := t.TempDir()
	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	b1 := &Book{ID: "b1", Title: "Old Title", autoTitle: "Old Title", Series: "My Series", autoSeries: "", normTitle: "oldtitle"}
	b2 := &Book{ID: "b2", Audio: true, Title: "New Title", autoTitle: "New Title", normTitle: "newtitle"}

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{tmp}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{"b1": {Series: strPtr("My Series")}},
		KOSync:    map[string]KOSyncEntry{},
	}
	booksList = []*Book{b1, b2}
	booksMap = map[string]*Book{"b1": b1, "b2": b2}
	mu.Unlock()

	// Send only title; series must NOT be cleared, and old b2 pointer must not be mutated in-place.
	req := httptest.NewRequest(http.MethodPost, "/api/lookup/apply", strings.NewReader(`{"items":[{"bookId":"b1","title":"New Title"}]}`))
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()
	handleAPILookupApply(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("handleAPILookupApply status = %d", rr.Code)
	}
	updatedB1 := getBook("b1")
	updatedB2 := getBook("b2")
	if updatedB1.Series != "My Series" {
		t.Fatalf("expected existing Series override to be preserved, got %q", updatedB1.Series)
	}
	if updatedB1.PairedID != "b2" || updatedB2.PairedID != "b1" {
		t.Fatalf("expected books to be paired after title match, got b1=%q b2=%q", updatedB1.PairedID, updatedB2.PairedID)
	}
	if b2.PairedID != "" {
		t.Fatalf("copy-on-write violated: old b2 snapshot pointer was mutated in-place")
	}
}
