package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFindDuplicateGroupsAndBatchDelete(t *testing.T) {
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "Audiobooks")
	d1 := filepath.Join(lib, "Matt Dinniman", "Dungeon Crawler Carl")
	d2 := filepath.Join(lib, "Dungeon Crawler Carl (MP3)")
	_ = os.MkdirAll(d1, 0755)
	_ = os.MkdirAll(d2, 0755)

	_ = os.WriteFile(filepath.Join(d1, "Dungeon Crawler Carl.m4b"), []byte("m4b-data"), 0644)
	_ = os.WriteFile(filepath.Join(d2, "01.mp3"), []byte("mp3-1"), 0644)
	_ = os.WriteFile(filepath.Join(d2, "02.mp3"), []byte("mp3-2"), 0644)

	ebDir := filepath.Join(lib, "Ebooks")
	_ = os.MkdirAll(ebDir, 0755)
	_ = os.WriteFile(filepath.Join(ebDir, "Dungeon Crawler Carl.epub"), []byte("epub-data"), 0644)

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

	rescanLibrary()
	groups := findDuplicateGroups()
	if len(groups) != 1 || !groups[0].Audio || len(groups[0].Items) != 2 {
		t.Fatalf("unexpected duplicate groups: %+v", groups)
	}

	var mp3ID string
	for _, it := range groups[0].Items {
		if it.Format == "MP3" {
			mp3ID = it.ID
		}
	}
	deleted, err := deleteBooksByIDs([]string{mp3ID})
	if err != nil || deleted != 1 {
		t.Fatalf("deleteBooksByIDs = (%d, %v), want (1, nil)", deleted, err)
	}
	if len(findDuplicateGroups()) != 0 {
		t.Fatalf("expected 0 duplicate groups after batch delete")
	}
}

func TestIsWithinFolders(t *testing.T) {
	tmp := t.TempDir()
	lib := filepath.Join(tmp, "Lib")
	_ = os.MkdirAll(lib, 0755)
	inside := filepath.Join(lib, "Author", "Book.epub")
	outside := filepath.Join(tmp, "Other", "Book.epub")
	if _, ok := isWithinFolders(inside, []string{lib}); !ok {
		t.Fatalf("expected inside path to be allowed")
	}
	if _, ok := isWithinFolders(outside, []string{lib}); ok {
		t.Fatalf("expected outside path to be rejected")
	}
}
