package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsBookExcludedByDirName(t *testing.T) {
	tmp := t.TempDir()
	bExcl := &Book{
		ID:    "1",
		Title: "Atomic Habits",
		files: []string{filepath.Join(tmp, "Audiobooks", "Summaries", "Atomic Habits", "01.mp3")},
	}
	bNormal := &Book{
		ID:    "2",
		Title: "Summaries Guide to Reading",
		files: []string{filepath.Join(tmp, "Audiobooks", "Other", "Summaries Guide", "01.mp3")},
	}
	excludes := effectiveExcludeDirs(Config{ExcludeDirs: []string{"Summaries"}})
	if !isBookExcluded(bExcl, excludes) {
		t.Fatalf("expected excluded folder book to be excluded")
	}
	if isBookExcluded(bNormal, excludes) {
		t.Fatalf("expected book outside excluded folder NOT to be excluded")
	}
	if len(effectiveExcludeDirs(Config{})) != 0 {
		t.Fatalf("expected empty default excludeDirs")
	}
}

func TestScanBookBridgeExcludesConfiguredDirAndFindsGaps(t *testing.T) {
	tmp := t.TempDir()
	libAudio := filepath.Join(tmp, "Audiobooks")
	libEbook := filepath.Join(tmp, "Ebooks")

	exclDir := filepath.Join(libAudio, "Summaries", "Deep Work")
	onlyAudioDir := filepath.Join(libAudio, "Pierce Brown", "Golden Son")
	pairedAudioDir := filepath.Join(libAudio, "Matt Dinniman", "Dungeon Crawler Carl")
	pairedEbookDir := filepath.Join(libEbook, "Matt Dinniman")
	onlyEbookDir := filepath.Join(libEbook, "John Williams")

	for _, d := range []string{exclDir, onlyAudioDir, pairedAudioDir, pairedEbookDir, onlyEbookDir} {
		_ = os.MkdirAll(d, 0755)
	}
	_ = os.WriteFile(filepath.Join(exclDir, "01.mp3"), []byte("summary"), 0644)
	_ = os.WriteFile(filepath.Join(onlyAudioDir, "Golden Son.m4b"), []byte("audio1"), 0644)
	_ = os.WriteFile(filepath.Join(pairedAudioDir, "Dungeon Crawler Carl.m4b"), []byte("audio2"), 0644)
	_ = os.WriteFile(filepath.Join(pairedEbookDir, "Dungeon Crawler Carl.epub"), []byte("ebook2"), 0644)
	_ = os.WriteFile(filepath.Join(onlyEbookDir, "Stoner.epub"), []byte("ebook3"), 0644)

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{libAudio, libEbook}, ExcludeDirs: []string{"Summaries"}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	rescanLibrary()
	res := scanBookBridge()

	if res.ExcludedCount != 1 {
		t.Fatalf("expected 1 excluded book, got %d", res.ExcludedCount)
	}
	if len(res.Paired) != 1 || res.Paired[0].Audio.Title != "Dungeon Crawler Carl" {
		t.Fatalf("expected 1 paired book (DCC), got %+v", res.Paired)
	}
	if len(res.MissingEbook) != 1 || res.MissingEbook[0].Title != "Golden Son" {
		t.Fatalf("expected 1 missing ebook (Golden Son), got %+v", res.MissingEbook)
	}
	if len(res.MissingAudio) != 1 || res.MissingAudio[0].Title != "Stoner" {
		t.Fatalf("expected 1 missing audio (Stoner), got %+v", res.MissingAudio)
	}
}

func TestExcludedDirPreserved(t *testing.T) {
	tmp := t.TempDir()
	bExcluded := &Book{
		ID:    "b1",
		Title: "Deep Work",
		files: []string{filepath.Join(tmp, "Audiobooks", "Excluded", "Deep Work", "01.mp3")},
	}
	bNormal := &Book{
		ID:    "b2",
		Title: "Sample Guide",
		files: []string{filepath.Join(tmp, "Audiobooks", "Regular", "Sample Guide", "01.mp3")},
	}

	if got := effectiveExcludeDirs(Config{}); len(got) != 0 {
		t.Fatalf("empty config should have no default excludes, got %v", got)
	}

	excludes := effectiveExcludeDirs(Config{ExcludeDirs: []string{"Excluded"}})
	if !isBookExcluded(bExcluded, excludes) {
		t.Fatalf("expected excluded folder to be excluded")
	}
	if isBookExcluded(bNormal, excludes) {
		t.Fatalf("book outside excluded folder must not be excluded")
	}
}
