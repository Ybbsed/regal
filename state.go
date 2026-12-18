package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// replaceFileAtomic ersetzt dst atomar durch tmp und versucht es bei kurzzeitigen
// Dateisperren (z. B. Antivirus/Indexer unter Windows) bis zu dreimal erneut.
func replaceFileAtomic(tmp, dst string) error {
	var err error
	for i := 0; i < 3; i++ {
		if err = os.Rename(tmp, dst); err == nil {
			return nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return err
}

func writeJSONAtomic(filePath string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmp, filePath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// writeStateFileLocked schreibt regal_data.json atomar. Die vorherige gültige Version
// bleibt als regal_data.json.bak erhalten. Aufrufer hält mu (Lock).
func writeStateFileLocked() error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(dataPath); err == nil {
		if bytes.Equal(old, b) {
			return nil // nichts geändert
		}
		if json.Valid(old) {
			bak := dataPath + ".bak"
			if err := os.WriteFile(bak+".tmp", old, 0600); err != nil {
				log.Printf("WARNUNG: Backup %s konnte nicht geschrieben werden: %v", bak, err)
			} else if err := replaceFileAtomic(bak+".tmp", bak); err != nil {
				_ = os.Remove(bak + ".tmp")
				log.Printf("WARNUNG: Backup %s konnte nicht ersetzt werden: %v", bak, err)
			}
		}
	}
	tmp := dataPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := replaceFileAtomic(tmp, dataPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// saveStateLocked speichert sofort (für kritische Änderungen). Aufrufer hält mu.
func saveStateLocked() {
	posDirty = false
	if flushTimer != nil {
		flushTimer.Stop()
		flushTimer = nil
	}
	if err := writeStateFileLocked(); err != nil {
		log.Printf("FEHLER: regal_data.json konnte nicht gespeichert werden: %v (neuer Versuch in 30 s)", err)
		posDirty = true
		posDirtySince = time.Now()
		flushTimer = time.AfterFunc(30*time.Second, flushPending)
	}
}

// schedulePosFlushLocked verzögert das Speichern von Positions-Updates:
// 3 s nach der letzten Änderung, spätestens 15 s nach der ersten. Aufrufer hält mu.
func schedulePosFlushLocked() {
	if !posDirty {
		posDirty = true
		posDirtySince = time.Now()
	}
	if flushTimer != nil {
		flushTimer.Stop()
	}
	delay := 3 * time.Second
	if rem := 15*time.Second - time.Since(posDirtySince); rem < delay {
		delay = rem
	}
	if delay < 0 {
		delay = 0
	}
	flushTimer = time.AfterFunc(delay, flushPending)
}

func flushPending() {
	mu.Lock()
	defer mu.Unlock()
	if posDirty {
		saveStateLocked()
	}
}

// syncKeyHash: sha256 über den MD5-Hex-Key, wie ihn KOReader als X-Auth-Key sendet.
func syncKeyHash(md5hex string) string {
	sum := sha256.Sum256([]byte(md5hex))
	return hex.EncodeToString(sum[:])
}

func hashSyncPass(pass string) string { return syncKeyHash(md5Hex([]byte(pass))) }

// replaceBookLocked ersetzt einen (unveränderlichen) Book-Zeiger durch eine geänderte Kopie.
func replaceBookLocked(nb *Book) {
	booksMap[nb.ID] = nb
	for i, b := range booksList {
		if b.ID == nb.ID {
			booksList[i] = nb
			return
		}
	}
}

// applyOverride setzt die Felder aus Auto-Werten + Override (nil = nicht überschrieben).
func (b *Book) applyOverride(ov MetaOverride) {
	b.Title, b.Author, b.Series = b.autoTitle, b.autoAuthor, b.autoSeries
	b.SeriesIndex, b.Description, b.Duration = b.autoSeriesIndex, b.autoDescription, b.autoDuration
	b.PairedID = ""
	b.Speed = 0
	if ov.Title != nil && *ov.Title != "" {
		b.Title = *ov.Title
	}
	if ov.Author != nil {
		b.Author = *ov.Author
	}
	if ov.Series != nil {
		b.Series = *ov.Series
	}
	if ov.SeriesIndex != nil {
		b.SeriesIndex = *ov.SeriesIndex
	}
	if ov.Description != nil {
		b.Description = *ov.Description
	}
	if ov.Duration > 0 && b.autoDuration == 0 {
		b.Duration = ov.Duration
	}
	if ov.Speed >= 0.5 && ov.Speed <= 3.0 {
		b.Speed = ov.Speed
	}
	if ov.PairedID != nil {
		b.PairedID = *ov.PairedID
	}
	b.normTitle = normalizeTitle(b.Title)
}

// pairBooks koppelt Hörbuch und E-Book (BookBridge). Bewusst gesetzte Overrides
// (auch "" = entkoppelt) werden nie vom Auto-Pairing überstimmt.
func pairBooks(list []*Book, byID map[string]*Book, overrides map[string]MetaOverride) {
	explicit := func(id string) bool { return overrides[id].PairedID != nil }
	ebookByNorm := map[string]*Book{}
	for _, b := range list {
		if !b.Audio && !b.Manga && b.normTitle != "" {
			ebookByNorm[b.normTitle] = b
		}
	}
	for _, b := range list {
		if b.PairedID != "" {
			other := byID[b.PairedID]
			if other == nil || other == b {
				b.PairedID = ""
				continue
			}
			if other.PairedID == "" && !explicit(other.ID) {
				other.PairedID = b.ID
			}
			continue
		}
		if explicit(b.ID) || !b.Audio || b.Manga || b.normTitle == "" {
			continue
		}
		if eb := ebookByNorm[b.normTitle]; eb != nil && eb.PairedID == "" && !explicit(eb.ID) {
			b.PairedID = eb.ID
			eb.PairedID = b.ID
		}
	}
}

func getBook(id string) *Book {
	mu.RLock()
	defer mu.RUnlock()
	return booksMap[id]
}

func readStateFile(p string) (AppState, error) {
	var s AppState
	b, err := os.ReadFile(p)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	return s, nil
}

func loadState() {
	defer func() {
		mu.Lock()
		if state.Config.ExcludeDirs == nil {
			state.Config.ExcludeDirs = []string{}
		}
		mu.Unlock()
	}()
	dataPath = filepath.Join(rootDir, "regal_data.json")
	cachePath = filepath.Join(rootDir, "regal_cache.json")
	coverDir = filepath.Join(rootDir, "regal_covers")

	if b, err := os.ReadFile(cachePath); err == nil {
		_ = json.Unmarshal(b, &metaCache)
	}

	needSave := false
	bakPath := dataPath + ".bak"
	_, statErr := os.Stat(dataPath)
	switch {
	case statErr == nil:
		s, err := readStateFile(dataPath)
		if err != nil {
			// Original bleibt zunächst unangetastet; vorher wird eine Kopie gesichert.
			corrupt := dataPath + ".corrupt-" + time.Now().Format("20060102-150405")
			raw, rerr := os.ReadFile(dataPath)
			if rerr == nil {
				rerr = os.WriteFile(corrupt, raw, 0644)
			}
			if rerr != nil {
				fatalf("%s ist beschädigt (%v) und konnte nicht gesichert werden (%v).\nDie Datei wurde nicht verändert.", dataPath, err, rerr)
			}
			fmt.Printf("WARNUNG: %s ist beschädigt (%v).\n         Kopie gesichert als %s\n", dataPath, err, corrupt)
			bs, berr := readStateFile(bakPath)
			if berr != nil {
				fatalf("Es gibt keine gültige Sicherung (%s: %v).\n%s bleibt unverändert (Kopie: %s).\nBitte reparieren oder entfernen und Regal neu starten.\nStart abgebrochen, damit keine Daten überschrieben werden.", bakPath, berr, dataPath, corrupt)
			}
			fmt.Printf("WARNUNG: Lade stattdessen die Sicherung %s (letzte Änderungen können fehlen).\n", bakPath)
			s = bs
			needSave = true
		}
		state = s
	case os.IsNotExist(statErr):
		if bs, berr := readStateFile(bakPath); berr == nil {
			fmt.Printf("WARNUNG: %s fehlt – lade Sicherung %s.\n", dataPath, bakPath)
			state = bs
			needSave = true
		} else if oldPos, err := os.ReadFile(filepath.Join(rootDir, "positionen.json")); err == nil {
			var legacy map[string]struct {
				Track int     `json:"Track"`
				Time  float64 `json:"Time"`
				P     float64 `json:"P"`
				At    int64   `json:"At"`
			}
			if json.Unmarshal(oldPos, &legacy) == nil {
				if state.Pos == nil {
					state.Pos = map[string]Pos{}
				}
				for k, v := range legacy {
					state.Pos[k] = Pos{Track: v.Track, Time: v.Time, P: v.P, At: v.At}
				}
			}
		}
	default:
		fatalf("%s ist nicht lesbar: %v", dataPath, statErr)
	}

	if len(state.Config.Folders) == 0 {
		defaultLib := filepath.Join(rootDir, "Bibliothek")
		if b, err := os.ReadFile(filepath.Join(rootDir, "ordner.txt")); err == nil {
			p := filepath.Clean(strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff")))
			if p != "" && p != "." {
				defaultLib = p
			}
		}
		state.Config.Folders = []string{defaultLib}
	}
	if state.Config.SyncUser == "" {
		state.Config.SyncUser = "regal"
	}
	// A2: Klartext-Passwort aus alten Dateien in einen Hash migrieren.
	if state.Config.SyncPass != "" {
		state.Config.SyncPassHash = hashSyncPass(state.Config.SyncPass)
		state.Config.SyncPass = ""
		needSave = true
	} else if state.Config.SyncPassHash == "" {
		state.Config.SyncPassHash = hashSyncPass("regal") // Default bei Erststart
		needSave = true
	}
	if state.Pos == nil {
		state.Pos = map[string]Pos{}
	}
	if state.Bookmarks == nil {
		state.Bookmarks = map[string][]Bookmark{}
	}
	if state.Overrides == nil {
		state.Overrides = map[string]MetaOverride{}
	}
	if state.KOSync == nil {
		state.KOSync = map[string]KOSyncEntry{}
	}

	for _, f := range state.Config.Folders {
		_ = os.MkdirAll(f, 0755)
	}
	if needSave {
		mu.Lock()
		saveStateLocked()
		mu.Unlock()
	}
}
