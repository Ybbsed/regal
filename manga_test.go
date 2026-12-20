package main

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func makeTestCBZ(t *testing.T, dst string, entries map[string][]byte) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(data)
	}
	_ = zw.Close()
	if err := os.WriteFile(dst, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
}

func makeTinyPNG(r, g, b uint8) []byte {
	var buf bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			im.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	_ = png.Encode(&buf, im)
	return buf.Bytes()
}

func TestMangaSortingCoversAndNestedFolders(t *testing.T) {
	tmp := t.TempDir()
	mangas := filepath.Join(tmp, "Mangas")

	csm := filepath.Join(mangas, "Chainsaw Man")
	_ = os.MkdirAll(csm, 0755)
	pngVol1 := makeTinyPNG(220, 40, 40)
	pngCh187 := makeTinyPNG(40, 40, 220)
	makeTestCBZ(t, filepath.Join(csm, "Chainsaw Man 187.cbz"), map[string][]byte{"001.png": pngCh187})
	makeTestCBZ(t, filepath.Join(csm, "Chainsaw Man 188.cbz"), map[string][]byte{"001.png": pngCh187})
	makeTestCBZ(t, filepath.Join(csm, "Chainsaw Man v10.cbz"), map[string][]byte{"001.png": pngCh187})
	makeTestCBZ(t, filepath.Join(csm, "Chainsaw Man v01.cbz"), map[string][]byte{"__MACOSX/._001.png": []byte("junk"), "001.png": pngVol1})
	makeTestCBZ(t, filepath.Join(csm, "Chainsaw Man v02.cbz"), map[string][]byte{"001.png": pngCh187})

	tcb := filepath.Join(mangas, "20th century boys", "20th century boys")
	_ = os.MkdirAll(tcb, 0755)
	makeTestCBZ(t, filepath.Join(tcb, "20th Century Boys v02.cbz"), map[string][]byte{"001.png": pngCh187})
	makeTestCBZ(t, filepath.Join(tcb, "20th Century Boys v01.cbz"), map[string][]byte{"001.png": pngVol1})

	dn := filepath.Join(mangas, "Death Note")
	_ = os.MkdirAll(dn, 0755)
	makeTestCBZ(t, filepath.Join(dn, "Death Note v01.cbr"), map[string][]byte{"001.png": pngVol1})
	makeTestCBZ(t, filepath.Join(dn, "Death Note v02.cbr"), map[string][]byte{"001.png": pngCh187})

	ff := filepath.Join(mangas, "Failure Frame")
	_ = os.MkdirAll(ff, 0755)
	_ = os.WriteFile(filepath.Join(ff, "Failure Frame v02 [Seven Seas].epub"), []byte("epub2"), 0644)
	_ = os.WriteFile(filepath.Join(ff, "Failure Frame v01 [Seven Seas].epub"), []byte("epub1"), 0644)

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{mangas}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	list := rescanLibrary()
	byTitle := map[string]*Book{}
	for _, b := range list {
		byTitle[b.Title] = b
	}

	if len(list) != 4 {
		t.Fatalf("expected 4 manga works, got %d (%v)", len(list), byTitle)
	}

	cm := byTitle["Chainsaw Man"]
	if cm == nil || !cm.Manga || len(cm.Names) != 5 {
		t.Fatalf("unexpected Chainsaw Man: %+v", cm)
	}
	wantOrder := []string{"Chainsaw Man v01.cbz", "Chainsaw Man v02.cbz", "Chainsaw Man v10.cbz", "Chainsaw Man 187.cbz", "Chainsaw Man 188.cbz"}
	for i, w := range wantOrder {
		if cm.Names[i] != w {
			t.Fatalf("Chainsaw Man order[%d] = %q, want %q (all=%v)", i, cm.Names[i], w, cm.Names)
		}
	}
	if !cm.HasCover || cm.coverKind != "cbz" {
		t.Fatalf("expected CBZ cover for Chainsaw Man, got kind=%q", cm.coverKind)
	}
	if !bytes.Equal(readCBZCoverForBook(cm), pngVol1) {
		t.Fatalf("expected Chainsaw Man cover to come from Volume 1")
	}

	tb := byTitle["20th century boys"]
	if tb == nil || tb.Author != "" || tb.Names[0] != "20th Century Boys v01.cbz" {
		t.Fatalf("unexpected 20th century boys: %+v", tb)
	}

	dnb := byTitle["Death Note"]
	if dnb == nil || !dnb.Manga || len(dnb.Names) != 2 || !dnb.HasCover {
		t.Fatalf("unexpected Death Note: %+v", dnb)
	}
	ffb := byTitle["Failure Frame"]
	if ffb == nil || !ffb.Manga || len(ffb.Names) != 2 || ffb.Names[0] != "Failure Frame v01 [Seven Seas].epub" {
		t.Fatalf("unexpected Failure Frame: %+v", ffb)
	}
}

func TestMangaVolumeZeroOrdering(t *testing.T) {
	b := &Book{
		Title: "Jujutsu Kaisen",
		Manga: true,
		files: []string{
			"Jujutsu Kaisen Special.cbz",
			"Jujutsu Kaisen Ch 10.cbz",
			"Jujutsu Kaisen v02.cbz",
			"Jujutsu Kaisen Ch 0.cbz",
			"Jujutsu Kaisen v01.cbz",
			"Jujutsu Kaisen v00.cbz",
		},
		Names: []string{
			"Jujutsu Kaisen Special.cbz",
			"Jujutsu Kaisen Ch 10.cbz",
			"Jujutsu Kaisen v02.cbz",
			"Jujutsu Kaisen Ch 0.cbz",
			"Jujutsu Kaisen v01.cbz",
			"Jujutsu Kaisen v00.cbz",
		},
	}
	sortMangaVolumes(b)
	want := []string{
		"Jujutsu Kaisen v00.cbz",
		"Jujutsu Kaisen v01.cbz",
		"Jujutsu Kaisen v02.cbz",
		"Jujutsu Kaisen Ch 0.cbz",
		"Jujutsu Kaisen Ch 10.cbz",
		"Jujutsu Kaisen Special.cbz",
	}
	for i, w := range want {
		if b.Names[i] != w {
			t.Fatalf("order[%d] = %q, want %q (all=%v)", i, b.Names[i], w, b.Names)
		}
	}
}
