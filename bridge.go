package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type BridgeEntry struct {
	ID             string  `json:"id"`
	Title          string  `json:"title"`
	Author         string  `json:"author"`
	Series         string  `json:"series,omitempty"`
	SeriesIndex    string  `json:"seriesIndex,omitempty"`
	Format         string  `json:"format"`
	Audio          bool    `json:"audio"`
	Duration       float64 `json:"duration,omitempty"`
	Size           int64   `json:"size,omitempty"`
	Shelf          string  `json:"shelf,omitempty"`
	Path           string  `json:"path,omitempty"`
	HasCover       bool    `json:"hasCover"`
	CoverVersion   int64   `json:"coverVersion,omitempty"`
	Progress       float64 `json:"progress"`
	Finished       bool    `json:"finished"`
	SearchQuery    string  `json:"searchQuery"`
	SuggestedID    string  `json:"suggestedId,omitempty"`
	SuggestedTitle string  `json:"suggestedTitle,omitempty"`
}

type BridgePair struct {
	Audio BridgeEntry `json:"audio"`
	Ebook BridgeEntry `json:"ebook"`
}

type BridgeScanResult struct {
	MissingEbook  []BridgeEntry `json:"missingEbook"`
	MissingAudio  []BridgeEntry `json:"missingAudio"`
	Paired        []BridgePair  `json:"paired"`
	ExcludedCount int           `json:"excludedCount"`
}

// effectiveExcludeDirs liefert die aktiven Ausschluss-Regeln (Standard: leer).
func effectiveExcludeDirs(cfg Config) []string {
	if cfg.ExcludeDirs == nil {
		return []string{}
	}
	out := make([]string, 0, len(cfg.ExcludeDirs))
	for _, d := range cfg.ExcludeDirs {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// isBookExcluded prueft, ob ein Buch in einem ausgeschlossenen Ordner liegt
// (z. B. "Samples" als Ordnername oder ein voller Pfad wie /Library/Samples).
func isBookExcluded(b *Book, excludes []string) bool {
	if b == nil || len(excludes) == 0 {
		return false
	}
	paths := b.files
	if len(paths) == 0 && b.Path != "" {
		paths = []string{b.Path}
	}

	for _, rawRule := range excludes {
		rule := strings.TrimSpace(rawRule)
		if rule == "" {
			continue
		}
		lowRule := strings.ToLower(strings.TrimRight(rule, `\/`))
		if lowRule == "" {
			continue
		}
		isPathRule := strings.ContainsAny(lowRule, `\/`)

		if !isPathRule && b.Shelf != "" && strings.EqualFold(strings.TrimSpace(b.Shelf), lowRule) {
			return true
		}

		for _, p := range paths {
			if p == "" {
				continue
			}
			cleanP := filepath.Clean(p)
			if isPathRule {
				absRule, err1 := filepath.Abs(rule)
				absFile, err2 := filepath.Abs(cleanP)
				if err1 == nil && err2 == nil {
					rLow := strings.ToLower(strings.TrimRight(absRule, `\/`))
					fLow := strings.ToLower(absFile)
					if fLow == rLow || strings.HasPrefix(fLow, rLow+string(os.PathSeparator)) {
						return true
					}
				}
			} else {
				dir := filepath.Dir(cleanP)
				for _, seg := range strings.FieldsFunc(dir, func(r rune) bool { return r == '\\' || r == '/' }) {
					if strings.EqualFold(seg, lowRule) {
						return true
					}
				}
			}
		}
	}
	return false
}

func buildSearchQuery(b *Book) string {
	t := strings.TrimSpace(b.Title)
	a := strings.TrimSpace(b.Author)
	if a == "" {
		return t
	}
	return strings.TrimSpace(t + " " + a)
}

func toBridgeEntry(b *Book, pos Pos) BridgeEntry {
	firstPath := b.Path
	if len(b.files) > 0 {
		firstPath = b.files[0]
	}
	return BridgeEntry{
		ID:           b.ID,
		Title:        b.Title,
		Author:       b.Author,
		Series:       b.Series,
		SeriesIndex:  b.SeriesIndex,
		Format:       b.Format,
		Audio:        b.Audio,
		Duration:     b.Duration,
		Size:         b.Size,
		Shelf:        b.Shelf,
		Path:         firstPath,
		HasCover:     b.HasCover,
		CoverVersion: b.CoverVersion,
		Progress:     pos.P,
		Finished:     pos.Finished,
		SearchQuery:  buildSearchQuery(b),
	}
}

func bridgeSortKey(e BridgeEntry) string {
	auth := e.Author
	if auth == "" {
		auth = "zzz"
	}
	return naturalKey(auth + "|" + e.Series + "|" + e.SeriesIndex + "|" + e.Title)
}

func scanBookBridge() BridgeScanResult {
	mu.RLock()
	snapshot := append([]*Book(nil), booksList...)
	byID := make(map[string]*Book, len(booksMap))
	for k, v := range booksMap {
		byID[k] = v
	}
	posSnap := make(map[string]Pos, len(state.Pos))
	for k, v := range state.Pos {
		posSnap[k] = v
	}
	excludes := effectiveExcludeDirs(state.Config)
	mu.RUnlock()

	res := BridgeScanResult{
		MissingEbook: []BridgeEntry{},
		MissingAudio: []BridgeEntry{},
		Paired:       []BridgePair{},
	}

	activeBooks := make([]*Book, 0, len(snapshot))
	for _, b := range snapshot {
		if b.Manga {
			continue
		}
		if isBookExcluded(b, excludes) {
			res.ExcludedCount++
			continue
		}
		activeBooks = append(activeBooks, b)
	}

	unpairedAudioByTitle := map[string][]*Book{}
	unpairedEbookByTitle := map[string][]*Book{}
	for _, b := range activeBooks {
		if b.PairedID != "" && byID[b.PairedID] != nil {
			continue
		}
		nt := normalizeTitle(b.Title)
		if len(nt) < 3 {
			continue
		}
		if b.Audio {
			unpairedAudioByTitle[nt] = append(unpairedAudioByTitle[nt], b)
		} else {
			unpairedEbookByTitle[nt] = append(unpairedEbookByTitle[nt], b)
		}
	}

	findCounterpart := func(b *Book) *Book {
		nt := normalizeTitle(b.Title)
		if len(nt) < 3 {
			return nil
		}
		pool := unpairedEbookByTitle[nt]
		if !b.Audio {
			pool = unpairedAudioByTitle[nt]
		}
		if len(pool) == 0 {
			return nil
		}
		aLast := authorLastNorm(b.Author)
		for _, cand := range pool {
			cLast := authorLastNorm(cand.Author)
			if aLast == "" || cLast == "" || aLast == cLast {
				return cand
			}
		}
		return nil
	}

	seenPairs := map[string]bool{}
	for _, b := range activeBooks {
		if b.PairedID != "" {
			if other := byID[b.PairedID]; other != nil && other.Audio != b.Audio && !isBookExcluded(other, excludes) {
				aud, ebk := b, other
				if !b.Audio {
					aud, ebk = other, b
				}
				pk := aud.ID + "|" + ebk.ID
				if !seenPairs[pk] {
					seenPairs[pk] = true
					res.Paired = append(res.Paired, BridgePair{
						Audio: toBridgeEntry(aud, posSnap[aud.ID]),
						Ebook: toBridgeEntry(ebk, posSnap[ebk.ID]),
					})
				}
				continue
			}
		}

		entry := toBridgeEntry(b, posSnap[b.ID])
		if sug := findCounterpart(b); sug != nil {
			entry.SuggestedID = sug.ID
			entry.SuggestedTitle = sug.Title
		}
		if b.Audio {
			res.MissingEbook = append(res.MissingEbook, entry)
		} else {
			res.MissingAudio = append(res.MissingAudio, entry)
		}
	}

	sort.Slice(res.MissingEbook, func(i, j int) bool { return bridgeSortKey(res.MissingEbook[i]) < bridgeSortKey(res.MissingEbook[j]) })
	sort.Slice(res.MissingAudio, func(i, j int) bool { return bridgeSortKey(res.MissingAudio[i]) < bridgeSortKey(res.MissingAudio[j]) })
	sort.Slice(res.Paired, func(i, j int) bool { return bridgeSortKey(res.Paired[i].Audio) < bridgeSortKey(res.Paired[j].Audio) })
	return res
}

func handleAPIBridgeScan(w http.ResponseWriter, r *http.Request) {
	res := scanBookBridge()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(res)
}
