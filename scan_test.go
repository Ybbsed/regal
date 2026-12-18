package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNaturalKeyAndNormalize(t *testing.T) {
	if !(naturalKey("Kapitel 2.mp3") < naturalKey("Kapitel 10.mp3")) {
		t.Fatalf("expected Kapitel 2 < Kapitel 10")
	}
	if got := normalizeTitle("Der Schwarm (Ungekürzt) - Hörbuch"); got != "derschwarm" {
		t.Fatalf("normalizeTitle = %q", got)
	}
}

func TestAlbumNameAndLiftDiscDirs(t *testing.T) {
	if got := albumName("Dune (Disc 2 of 4)"); got != "Dune" {
		t.Fatalf("albumName = %q", got)
	}
	if got := albumName("Unknown Album"); got != "" {
		t.Fatalf("expected empty generic album, got %q", got)
	}
	root := filepath.Join("lib")
	dir := filepath.Join(root, "Autor", "Buch", "CD 1")
	if got := liftDiscDirs(dir, root); got != filepath.Join(root, "Autor", "Buch") {
		t.Fatalf("liftDiscDirs = %q", got)
	}
	direct := filepath.Join(root, "CD 1")
	if got := liftDiscDirs(direct, root); got != direct {
		t.Fatalf("expected no lift into root, got %q", got)
	}
}

func TestRescanLibraryGrouping(t *testing.T) {
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "Bibliothek")
	cd1 := filepath.Join(lib, "Frank Herbert", "Dune", "CD 1")
	cd2 := filepath.Join(lib, "Frank Herbert", "Dune", "CD 2")
	_ = os.MkdirAll(cd1, 0755)
	_ = os.MkdirAll(cd2, 0755)
	_ = os.WriteFile(filepath.Join(cd1, "01.mp3"), []byte("dummy"), 0644)
	_ = os.WriteFile(filepath.Join(cd2, "02.mp3"), []byte("dummy"), 0644)
	_ = os.WriteFile(filepath.Join(lib, "Frank Herbert", "Dune", "cover.jpg"), []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0644)
	ebDir := filepath.Join(lib, "Ebooks")
	_ = os.MkdirAll(ebDir, 0755)
	_ = os.WriteFile(filepath.Join(ebDir, "Dune.epub"), []byte("not-a-zip"), 0644)

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{lib}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	list := rescanLibrary()
	if len(list) != 2 {
		t.Fatalf("expected 2 books, got %d", len(list))
	}
	var ab, eb *Book
	for _, b := range list {
		if b.Audio {
			ab = b
		} else {
			eb = b
		}
	}
	if ab == nil || eb == nil || len(ab.Names) != 2 || !ab.HasCover || ab.PairedID != eb.ID {
		t.Fatalf("grouping/cover/pairing mismatch")
	}
}

func TestRescanLibraryGroupsCBZByMangaFolder(t *testing.T) {
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "Comics")
	one := filepath.Join(lib, "Demon Slayer")
	two := filepath.Join(lib, "Chainsaw Man")
	_ = os.MkdirAll(one, 0755)
	_ = os.MkdirAll(two, 0755)
	_ = os.WriteFile(filepath.Join(one, "Demon Slayer Vol 1.cbz"), []byte("cbz1"), 0644)
	_ = os.WriteFile(filepath.Join(one, "Demon Slayer Vol 2.cbz"), []byte("cbz2"), 0644)
	_ = os.WriteFile(filepath.Join(one, "Demon Slayer Vol 10.cbz"), []byte("cbz10"), 0644)
	_ = os.WriteFile(filepath.Join(two, "Chainsaw Man Vol 1.cbz"), []byte("cbz3"), 0644)
	// Dateien direkt im Bibliotheks-Root werden absichtlich nicht zusammengefasst.
	_ = os.WriteFile(filepath.Join(lib, "Standalone.cbz"), []byte("cbz4"), 0644)

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{lib}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	list := rescanLibrary()
	var mangas []*Book
	var standalone []*Book
	for _, b := range list {
		if b.Manga {
			mangas = append(mangas, b)
		} else {
			standalone = append(standalone, b)
		}
	}
	if len(mangas) != 2 {
		t.Fatalf("expected 2 manga works, got %d", len(mangas))
	}
	if len(standalone) != 1 || standalone[0].Format != "CBZ" {
		t.Fatalf("expected one standalone CBZ ebook, got %#v", standalone)
	}
	var demon *Book
	for _, b := range mangas {
		if b.Title == "Demon Slayer" {
			demon = b
		}
	}
	if demon == nil || len(demon.Names) != 3 || demon.Names[0] != "Demon Slayer Vol 1.cbz" || demon.Names[1] != "Demon Slayer Vol 2.cbz" || demon.Names[2] != "Demon Slayer Vol 10.cbz" {
		t.Fatalf("Demon Slayer volumes not grouped/naturally sorted: %#v", demon)
	}
}
