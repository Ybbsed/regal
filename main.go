package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed index.html
var page []byte

var version = "1.0.0"

// ---------------- Startup ----------------

func fatalf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	log.Printf("FEHLER: %s", msg)
	showFatalError(msg)
	os.Exit(1)
}

func resolvePort() int {
	if raw := strings.TrimSpace(os.Getenv("REGAL_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 1024 && p <= 65535 {
			return p
		}
		log.Printf("WARNUNG: Ungueltiger REGAL_PORT=%q – nutze Standard 8765", raw)
	}
	return 8765
}

func resolveRootDir() string {
	if custom := strings.TrimSpace(os.Getenv("REGAL_DATA")); custom != "" {
		if abs, err := filepath.Abs(custom); err == nil {
			_ = os.MkdirAll(abs, 0755)
			return abs
		}
	}
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	if strings.Contains(strings.ToLower(dir), "go-build") {
		if wd, err := os.Getwd(); err == nil {
			return wd
		}
	}
	return dir
}

func main() {
	rootDir = resolveRootDir()
	port := resolvePort()

	l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		openAppWindow(port)
		return
	}

	closeLog := setupLogFile(rootDir)
	defer closeLog()

	loadState()
	rescanLibrary()

	http.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	http.HandleFunc("GET /manifest.json", handleManifest)
	http.HandleFunc("GET /icon.svg", handleIconSVG)

	http.HandleFunc("GET /api/state", handleAPIState)
	http.HandleFunc("GET /api/bridge/scan", handleAPIBridgeScan)
	http.HandleFunc("GET /api/skins", handleAPISkins)
	http.HandleFunc("GET /skins/{id}", handleSkinCSS)
	http.HandleFunc("GET /api/pos", handleAPIPosAll)
	http.HandleFunc("POST /api/rescan", handleAPIRescan)
	http.HandleFunc("POST /api/pos/{id}", handleAPIPos)
	http.HandleFunc("POST /api/meta/{id}", handleAPIMeta)
	http.HandleFunc("GET /api/dupes", handleAPIDupes)
	http.HandleFunc("POST /api/reveal/{id}", handleAPIReveal)
	http.HandleFunc("POST /api/delete/{id}", handleAPIDeleteBook)
	http.HandleFunc("POST /api/delete-batch", handleAPIDeleteBatch)
	http.HandleFunc("POST /api/lookup/search", handleAPILookupSearch)
	http.HandleFunc("POST /api/lookup/scan", handleAPILookupScan)
	http.HandleFunc("POST /api/lookup/apply", handleAPILookupApply)
	http.HandleFunc("POST /api/cover/{id}", handleAPICoverUpload)
	http.HandleFunc("POST /api/bookmarks/{id}", handleAPIBookmarks)
	http.HandleFunc("POST /api/config", handleAPIConfig)
	http.HandleFunc("POST /api/upload", handleAPIUpload)

	http.HandleFunc("GET /cover/{id}", handleCover)
	http.HandleFunc("GET /file/{id}/{n}/{name}", handleFile)

	http.HandleFunc("GET /opds", handleOPDSRoot)
	http.HandleFunc("GET /opds/", handleOPDSRoot)
	http.HandleFunc("GET /opds/opensearch.xml", handleOPDSOpenSearch)
	http.HandleFunc("GET /opds/authors", func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("kind", "authors")
		handleOPDSGroups(w, r)
	})
	http.HandleFunc("GET /opds/series", func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("kind", "series")
		handleOPDSGroups(w, r)
	})
	http.HandleFunc("GET /opds/group/{kind}/{name}", handleOPDSGroupItems)
	http.HandleFunc("GET /opds/{mode}", handleOPDSBooks)

	for _, prefix := range []string{"", "/kosync"} {
		http.HandleFunc("POST "+prefix+"/users/create", handleKOSyncCreate)
		http.HandleFunc("GET "+prefix+"/users/auth", handleKOSyncAuth)
		http.HandleFunc("PUT "+prefix+"/syncs/progress", handleKOSyncPut)
		http.HandleFunc("GET "+prefix+"/syncs/progress/{doc}", handleKOSyncGet)
	}

	ip := localIP()
	logBannerf("Regal %s laeuft im Hintergrund (Tray-Icon neben der Uhr).\n\n", version)
	logBannerf("  PC:            http://localhost:%d\n", port)
	logBannerf("  Handy (PWA):   http://%s:%d\n", ip, port)
	logBannerf("  KOReader OPDS: http://%s:%d/opds\n", ip, port)
	logBannerf("  KOReader Sync: http://%s:%d/kosync  (User: %s)\n", ip, port, state.Config.SyncUser)
	if state.Config.SyncPassHash == hashSyncPass("regal") {
		logBannerf("  WARNUNG:       KOReader Sync nutzt noch das Standard-Passwort (regal) - in den Einstellungen aendern!\n")
	}
	logBannerf("  Datenordner:   %s\n\n", rootDir)
	logBannerf("  Ordner:        %s (%d Titel gefunden)\n", strings.Join(state.Config.Folders, ", "), len(booksList))
	logBannerf("  Skins:         %d verfuegbar (eigene .css in %s)\n", len(listSkins()), skinDir())

	for _, f := range state.Config.Folders {
		abs, err := filepath.Abs(f)
		if err != nil {
			abs = f
		}
		n := 0
		for _, b := range booksList {
			if r, err := filepath.Rel(abs, b.files[0]); err == nil && !strings.HasPrefix(r, "..") {
				n++
			}
		}
		logBannerf("    %5d  %s\n", n, f)
	}
	logBannerf("\n")

	if os.Getenv("REGAL_NO_BROWSER") != "1" {
		go openAppWindow(port)
	}

	// A1: CSRF-Schutz fuer mutierende /api/*-Aufrufe; D1: geordnetes Beenden mit Flush.
	srv := &http.Server{
		Handler:           hostGuard(csrfGuard(http.DefaultServeMux)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, shutdown := context.WithCancel(sigCtx)
	defer shutdown()

	trayDone := make(chan struct{})
	go func() {
		defer close(trayDone)
		runTray(ctx, port, shutdown)
	}()

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(l) }()
	select {
	case <-ctx.Done():
		logBannerf("\nBeende Regal – speichere Daten ...\n")
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			log.Printf("Server-Fehler: %v", err)
		}
		shutdown()
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(sctx)
	cancel()
	flushPending()
	select {
	case <-trayDone:
	case <-time.After(2 * time.Second):
	}
}
