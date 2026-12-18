package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type DupeItem struct {
	ID           string  `json:"id"`
	Title        string  `json:"title"`
	Author       string  `json:"author"`
	Format       string  `json:"format"`
	Audio        bool    `json:"audio"`
	Duration     float64 `json:"duration"`
	Size         int64   `json:"size"`
	Tracks       int     `json:"tracks"`
	Shelf        string  `json:"shelf,omitempty"`
	Path         string  `json:"path"`
	Dir          string  `json:"dir"`
	HasCover     bool    `json:"hasCover"`
	CoverVersion int64   `json:"coverVersion"`
	Progress     float64 `json:"progress"`
	Finished     bool    `json:"finished"`
	Paired       bool    `json:"paired"`
}

type DupeGroup struct {
	Key         string     `json:"key"`
	Title       string     `json:"title"`
	Author      string     `json:"author"`
	Audio       bool       `json:"audio"`
	Reason      string     `json:"reason"`
	WastedBytes int64      `json:"wastedBytes"`
	Items       []DupeItem `json:"items"`
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func fastFileHash(p string, size int64) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	var buf [65536]byte
	n, _ := io.ReadFull(f, buf[:])
	if n > 0 {
		h.Write(buf[:n])
	}
	if size > 65536 {
		if _, err := f.Seek(size-65536, io.SeekStart); err == nil {
			n2, _ := io.ReadFull(f, buf[:])
			if n2 > 0 {
				h.Write(buf[:n2])
			}
		}
	}
	return fmt.Sprintf("%d:%s", size, hex.EncodeToString(h.Sum(nil))[:24])
}

func authorLastNorm(author string) string {
	a := strings.ToLower(strings.TrimSpace(author))
	if a == "" {
		return ""
	}
	parts := strings.Fields(reNonAlnm.ReplaceAllString(a, " "))
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

func findDuplicateGroups() []DupeGroup {
	groups, _ := findDuplicateGroupsWithStats()
	return groups
}

func findDuplicateGroupsWithStats() ([]DupeGroup, int) {
	mu.RLock()
	snapshot := append([]*Book(nil), booksList...)
	excludes := effectiveExcludeDirs(state.Config)
	posSnap := make(map[string]Pos, len(state.Pos))
	for k, v := range state.Pos {
		posSnap[k] = v
	}
	mu.RUnlock()

	type entry struct {
		book     *Book
		normT    string
		normAuth string
		fileHash string
	}

	excludedCount := 0
	filtered := make([]*Book, 0, len(snapshot))
	for _, b := range snapshot {
		if isBookExcluded(b, excludes) {
			excludedCount++
			continue
		}
		filtered = append(filtered, b)
	}
	snapshot = filtered

	singleSizes := map[int64]int{}
	for _, b := range snapshot {
		if len(b.files) == 1 && b.Size > 0 {
			singleSizes[b.Size]++
		}
	}

	entries := make([]entry, 0, len(snapshot))
	for _, b := range snapshot {
		if len(b.files) == 0 {
			continue
		}
		fh := ""
		if len(b.files) == 1 && singleSizes[b.Size] > 1 {
			fh = fastFileHash(b.files[0], b.Size)
		}
		entries = append(entries, entry{
			book:     b,
			normT:    normalizeTitle(b.Title),
			normAuth: authorLastNorm(b.Author),
			fileHash: fh,
		})
	}

	parent := make([]int, len(entries))
	reasonMap := map[int]string{}
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(i, j int, reason string) {
		ri, rj := find(i), find(j)
		if ri == rj {
			return
		}
		if ri > rj {
			ri, rj = rj, ri
		}
		parent[rj] = ri
		if reasonMap[ri] == "" || strings.HasPrefix(reason, "Identisch") {
			reasonMap[ri] = reason
		}
	}

	byHash := map[string]int{}
	byPartialMD5 := map[string]int{}
	byTitleAuthor := map[string]int{}
	byTitleOnly := map[string][]int{}

	for i, e := range entries {
		b := e.book
		kindPrefix := "ebook|"
		if b.Audio {
			kindPrefix = "audio|"
		} else if b.Manga {
			kindPrefix = "manga|"
		}
		if e.fileHash != "" {
			hk := kindPrefix + e.fileHash
			if prev, ok := byHash[hk]; ok {
				union(prev, i, "Identische Datei (Hash)")
			} else {
				byHash[hk] = i
			}
		}
		if !b.Audio && b.PartialMD5 != "" {
			pk := kindPrefix + b.PartialMD5
			if prev, ok := byPartialMD5[pk]; ok {
				union(prev, i, "Identischer Datei-Hash")
			} else {
				byPartialMD5[pk] = i
			}
		}
		if len(e.normT) >= 3 {
			if e.normAuth != "" {
				tak := kindPrefix + e.normT + "|" + e.normAuth
				if prev, ok := byTitleAuthor[tak]; ok {
					union(prev, i, "Gleicher Titel & Autor")
				} else {
					byTitleAuthor[tak] = i
				}
			}
			byTitleOnly[kindPrefix+e.normT] = append(byTitleOnly[kindPrefix+e.normT], i)
		}
	}

	for _, idxs := range byTitleOnly {
		if len(idxs) < 2 {
			continue
		}
		for k := 1; k < len(idxs); k++ {
			a, c := entries[idxs[0]], entries[idxs[k]]
			if a.normAuth == "" || c.normAuth == "" || a.normAuth == c.normAuth {
				union(idxs[0], idxs[k], "Gleicher Titel")
			}
		}
	}

	grouped := map[int][]int{}
	for i := range entries {
		r := find(i)
		grouped[r] = append(grouped[r], i)
	}

	var out []DupeGroup
	for rootIdx, idxs := range grouped {
		if len(idxs) < 2 {
			continue
		}
		items := make([]DupeItem, 0, len(idxs))
		formats := map[string]bool{}
		var totalBytes, maxBytes int64
		for _, idx := range idxs {
			b := entries[idx].book
			p := posSnap[b.ID]
			firstPath := b.files[0]
			formats[b.Format] = true
			totalBytes += b.Size
			if b.Size > maxBytes {
				maxBytes = b.Size
			}
			items = append(items, DupeItem{
				ID:           b.ID,
				Title:        b.Title,
				Author:       b.Author,
				Format:       b.Format,
				Audio:        b.Audio,
				Duration:     b.Duration,
				Size:         b.Size,
				Tracks:       len(b.files),
				Shelf:        b.Shelf,
				Path:         firstPath,
				Dir:          filepath.Dir(firstPath),
				HasCover:     b.HasCover,
				CoverVersion: b.CoverVersion,
				Progress:     p.P,
				Finished:     p.Finished,
				Paired:       b.PairedID != "",
			})
		}
		sort.Slice(items, func(i, j int) bool {
			return naturalKey(items[i].Path) < naturalKey(items[j].Path)
		})

		reason := reasonMap[rootIdx]
		if reason == "" {
			reason = "Gleicher Titel"
		}
		if len(formats) > 1 {
			fl := make([]string, 0, len(formats))
			for f := range formats {
				fl = append(fl, f)
			}
			sort.Strings(fl)
			reason += " (" + strings.Join(fl, " vs. ") + ")"
		}

		out = append(out, DupeGroup{
			Key:         items[0].ID,
			Title:       items[0].Title,
			Author:      items[0].Author,
			Audio:       items[0].Audio,
			Reason:      reason,
			WastedBytes: totalBytes - maxBytes,
			Items:       items,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].WastedBytes != out[j].WastedBytes {
			return out[i].WastedBytes > out[j].WastedBytes
		}
		return naturalKey(out[i].Title) < naturalKey(out[j].Title)
	})
	return out, excludedCount
}

func handleAPIDupes(w http.ResponseWriter, r *http.Request) {
	groups, excluded := findDuplicateGroupsWithStats()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"groups": groups, "excluded": excluded})
}

func handleAPIReveal(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	b := getBook(r.PathValue("id"))
	if b == nil || len(b.files) == 0 {
		http.NotFound(w, r)
		return
	}
	if err := revealInExplorer(b.files[0]); err != nil {
		http.Error(w, "Datei nicht gefunden: "+err.Error(), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// resolveCanonicalPath löst Symlinks/Junctions bis zum tiefsten existierenden Ordner auf.
func resolveCanonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := abs
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func isWithinFolders(target string, folders []string) (string, bool) {
	absTarget, err := resolveCanonicalPath(target)
	if err != nil {
		return "", false
	}
	for _, root := range folders {
		absRoot, err := resolveCanonicalPath(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absTarget)
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return absRoot, true
		}
	}
	return "", false
}

// trashFilesBatch verschiebt viele Dateien auf Windows in EINEM PowerShell-Aufruf in den Papierkorb.
func trashFilesBatch(paths []string) {
	if len(paths) == 0 {
		return
	}
	if runtime.GOOS == "windows" {
		var stdinBuf bytes.Buffer
		for _, p := range paths {
			stdinBuf.WriteString(p)
			stdinBuf.WriteByte('\n')
		}
		ps := `Add-Type -AssemblyName Microsoft.VisualBasic; ` +
			`$input | ForEach-Object { $p = $_.Trim(); if ($p -and (Test-Path -LiteralPath $p)) { ` +
			`try { [Microsoft.VisualBasic.FileIO.FileSystem]::DeleteFile($p, 'OnlyErrorDialogs', 'SendToRecycleBin') } catch {} } }`
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
		cmd.Stdin = &stdinBuf
		_ = cmd.Run()
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			_ = os.Remove(p)
		}
	}
}

func deleteBooksByIDs(ids []string) (int, error) {
	mu.RLock()
	folders := append([]string(nil), state.Config.Folders...)
	mu.RUnlock()

	type targetBook struct {
		id    string
		files []string
		roots []string
	}
	var targets []targetBook
	seenID := map[string]bool{}
	var allFiles []string

	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seenID[id] {
			continue
		}
		seenID[id] = true
		b := getBook(id)
		if b == nil || len(b.files) == 0 {
			continue
		}
		files := append([]string(nil), b.files...)
		roots := make([]string, len(files))
		for i, f := range files {
			root, ok := isWithinFolders(f, folders)
			if !ok {
				return 0, fmt.Errorf("Datei liegt ausserhalb der Bibliotheksordner: %s", f)
			}
			roots[i] = root
		}
		targets = append(targets, targetBook{id: id, files: files, roots: roots})
		allFiles = append(allFiles, files...)
	}

	if len(targets) == 0 {
		return 0, nil
	}

	trashFilesBatch(allFiles)

	var deletedTargets []targetBook
	var firstErr error
	for _, tb := range targets {
		allRemoved := true
		for i, f := range tb.files {
			if _, err := os.Stat(f); err == nil {
				allRemoved = false
				if firstErr == nil {
					firstErr = fmt.Errorf("Datei konnte nicht geloescht werden: %s", f)
				}
				continue
			}
			dir, derr := resolveCanonicalPath(filepath.Dir(f))
			if derr != nil {
				dir = filepath.Dir(f)
			}
			root := tb.roots[i]
			for step := 0; step < 3; step++ {
				rel, rerr := filepath.Rel(root, dir)
				if rerr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					break
				}
				entries, err := os.ReadDir(dir)
				if err != nil || len(entries) > 0 {
					break
				}
				_ = os.Remove(dir)
				dir = filepath.Dir(dir)
			}
		}
		if allRemoved {
			_ = os.Remove(filepath.Join(coverDir, tb.id+".img"))
			_ = os.Remove(filepath.Join(coverDir, "auto_cbr_"+tb.id+".img"))
			deletedTargets = append(deletedTargets, tb)
		}
	}

	if len(deletedTargets) > 0 {
		mu.Lock()
		for _, tb := range deletedTargets {
			delete(state.Pos, tb.id)
			delete(state.Bookmarks, tb.id)
			delete(state.Overrides, tb.id)
		}
		saveStateLocked()
		mu.Unlock()
		rescanLibrary()
	}
	return len(deletedTargets), firstErr
}

func handleAPIDeleteBook(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	n, err := deleteBooksByIDs([]string{r.PathValue("id")})
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func handleAPIDeleteBatch(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	n, err := deleteBooksByIDs(req.IDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"deleted": n})
}
