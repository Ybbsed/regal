package main

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	reMangaVolTag  = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[])(?:vol(?:ume)?\.?|v\.?|band|bd\.?|tome|book|omnibus)\s*#?0*(\d+(?:\.\d+)?)\b`)
	reMangaChapTag = regexp.MustCompile(`(?i)(?:^|[\s._\-\(\[])(?:ch(?:ap(?:ter)?)?\.?|c\.?|kap(?:itel)?\.?|#)\s*0*(\d+(?:\.\d+)?)\b`)
	reMangaSpecial = regexp.MustCompile(`(?i)\b(?:extra|special|bonus|omake|oneshot|one[\s\-]?shot|side[\s\-]?story|fanbook|databook|guidebook|artbook|character[\s\-]?book)\b`)
	reNumToken     = regexp.MustCompile(`(\d+(?:\.\d+)?)`)
)

func isComicExt(ext string) bool {
	ext = strings.ToLower(ext)
	return ext == ".cbz" || ext == ".cbr"
}

func isMangaLibraryFolder(root string) bool {
	base := strings.ToLower(filepath.Base(filepath.Clean(root)))
	return strings.Contains(base, "manga") || strings.Contains(base, "comic")
}

// mangaGroupDir bestimmt den Manga-Werk-Ordner fuer eine Datei oder "" wenn sie kein Manga ist.
func mangaGroupDir(filePath, libRoot string) string {
	ext := strings.ToLower(filepath.Ext(filePath))
	dir := filepath.Dir(filePath)
	if dir == libRoot {
		return ""
	}
	if isMangaLibraryFolder(libRoot) {
		switch ext {
		case ".cbz", ".cbr", ".epub", ".pdf":
			rel, err := filepath.Rel(libRoot, filePath)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				return ""
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if len(parts) < 2 || parts[0] == "" {
				return ""
			}
			return filepath.Join(libRoot, parts[0])
		default:
			return ""
		}
	}
	if isComicExt(ext) {
		return dir
	}
	return ""
}

type mangaOrderKey struct {
	tier int     // 1 = Volume (Band >= 1), 2 = Kapitel / reine Nummer, 3 = Band 0 / Special / Unnummeriert
	num  float64 // extrahierte Band- oder Kapitelnummer
	nat  string  // natuerlicher Tiebreaker ueber Dateiname
}

func parseMangaFileOrder(filePath, mangaTitle string, folderHasExplicitVols bool) mangaOrderKey {
	base := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	nat := naturalKey(base)

	clean := strings.TrimSpace(reBracket.ReplaceAllString(base, " "))
	if clean == "" {
		clean = base
	}

	if m := reMangaVolTag.FindStringSubmatch(clean); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			tier := 1
			if v == 0 {
				tier = 3
			}
			return mangaOrderKey{tier: tier, num: v, nat: nat}
		}
	}

	if m := reMangaChapTag.FindStringSubmatch(clean); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			tier := 2
			if v == 0 {
				tier = 3
			}
			return mangaOrderKey{tier: tier, num: v, nat: nat}
		}
	}

	if reMangaSpecial.MatchString(clean) {
		return mangaOrderKey{tier: 3, num: 999999, nat: nat}
	}

	rest := clean
	lowRest := strings.ToLower(rest)
	lowTitle := strings.ToLower(strings.TrimSpace(mangaTitle))
	if lowTitle != "" && strings.HasPrefix(lowRest, lowTitle) {
		rest = strings.TrimSpace(rest[len(lowTitle):])
	}
	matches := reNumToken.FindAllStringSubmatch(rest, -1)
	if len(matches) == 0 && rest != clean {
		matches = reNumToken.FindAllStringSubmatch(clean, -1)
	}
	if len(matches) > 0 {
		last := matches[len(matches)-1][1]
		if v, err := strconv.ParseFloat(last, 64); err == nil {
			tier := 1
			if folderHasExplicitVols {
				tier = 2
			}
			if v == 0 {
				tier = 3
			}
			return mangaOrderKey{tier: tier, num: v, nat: nat}
		}
	}

	return mangaOrderKey{tier: 3, num: 999999, nat: nat}
}

// sortMangaVolumes sortiert alle Dateien eines Manga-Werks ab Band 1 (Volumes -> Kapitel -> Specials).
func sortMangaVolumes(b *Book) {
	n := len(b.files)
	if n <= 1 {
		return
	}
	hasExplicitVols := false
	for _, p := range b.files {
		base := reBracket.ReplaceAllString(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), " ")
		if reMangaVolTag.MatchString(base) {
			hasExplicitVols = true
			break
		}
	}

	type row struct {
		file string
		name string
		size int64
		dur  float64
		key  mangaOrderKey
	}
	rows := make([]row, n)
	for i := 0; i < n; i++ {
		var sz int64
		if i < len(b.FileSizes) {
			sz = b.FileSizes[i]
		}
		var dur float64
		if i < len(b.FileDurations) {
			dur = b.FileDurations[i]
		}
		rows[i] = row{
			file: b.files[i],
			name: b.Names[i],
			size: sz,
			dur:  dur,
			key:  parseMangaFileOrder(b.files[i], b.Title, hasExplicitVols),
		}
	}

	sort.SliceStable(rows, func(i, j int) bool {
		a, c := rows[i].key, rows[j].key
		if a.tier != c.tier {
			return a.tier < c.tier
		}
		if a.num != c.num {
			return a.num < c.num
		}
		return a.nat < c.nat
	})

	for i, r := range rows {
		b.files[i] = r.file
		b.Names[i] = r.name
		if i < len(b.FileSizes) {
			b.FileSizes[i] = r.size
		}
		if i < len(b.FileDurations) {
			b.FileDurations[i] = r.dur
		}
	}
}

// ---------------- CBZ / CBR Cover-Extraktion (immer aus Band 1) ----------------

func isImageEntryName(name string) bool {
	slash := strings.ReplaceAll(name, "\\", "/")
	if strings.HasSuffix(slash, "/") {
		return false
	}
	low := strings.ToLower(slash)
	if strings.Contains(low, "__macosx/") {
		return false
	}
	base := filepath.Base(slash)
	if base == "" || strings.HasPrefix(base, ".") {
		return false
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif":
		return true
	}
	return false
}

func pickBestComicCoverEntry(names []string) string {
	imgs := make([]string, 0, len(names))
	for _, n := range names {
		if isImageEntryName(n) {
			imgs = append(imgs, n)
		}
	}
	if len(imgs) == 0 {
		return ""
	}
	sort.Slice(imgs, func(i, j int) bool {
		return naturalKey(imgs[i]) < naturalKey(imgs[j])
	})
	limit := len(imgs)
	if limit > 6 {
		limit = 6
	}
	for i := 0; i < limit; i++ {
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.ReplaceAll(imgs[i], "\\", "/")), filepath.Ext(imgs[i])))
		if base == "cover" || base == "folder" || strings.HasPrefix(base, "cover_") || strings.HasSuffix(base, "_cover") {
			return imgs[i]
		}
	}
	return imgs[0]
}

func findFirstCBZImage(cbzPath string) (string, bool) {
	z, err := zip.OpenReader(cbzPath)
	if err != nil {
		return "", false
	}
	defer z.Close()
	names := make([]string, 0, len(z.File))
	for _, f := range z.File {
		if !f.FileInfo().IsDir() {
			names = append(names, f.Name)
		}
	}
	best := pickBestComicCoverEntry(names)
	if best == "" {
		return "", false
	}
	if data := readZipFile(z, best, 16<<20); len(data) > 0 && validImage(data) {
		return best, true
	}
	sort.Slice(names, func(i, j int) bool { return naturalKey(names[i]) < naturalKey(names[j]) })
	tried := 0
	for _, n := range names {
		if n == best || !isImageEntryName(n) {
			continue
		}
		if data := readZipFile(z, n, 16<<20); len(data) > 0 && validImage(data) {
			return n, true
		}
		tried++
		if tried >= 5 {
			break
		}
	}
	return "", false
}

func readCBZCoverForBook(b *Book) []byte {
	if b == nil || len(b.files) == 0 || b.coverRef == "" {
		return nil
	}
	idx := 0
	entry := b.coverRef
	if i := strings.IndexByte(b.coverRef, '|'); i > 0 {
		if parsed, err := strconv.Atoi(b.coverRef[:i]); err == nil && parsed >= 0 && parsed < len(b.files) {
			idx = parsed
			entry = b.coverRef[i+1:]
		}
	}
	z, err := zip.OpenReader(b.files[idx])
	if err != nil {
		return nil
	}
	defer z.Close()
	return readZipFile(z, entry, 16<<20)
}

func findExternalTool(names []string, winPaths []string) string {
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	for _, p := range winPaths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// isSafeArchiveEntry blockiert Argument-Injection (-/@) und Traversal in Archiv-Einträgen.
func isSafeArchiveEntry(entry string) bool {
	if entry == "" || strings.HasPrefix(entry, "-") || strings.HasPrefix(entry, "@") {
		return false
	}
	if strings.ContainsAny(entry, "\x00\r\n") {
		return false
	}
	slash := strings.ReplaceAll(entry, "\\", "/")
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func runToolLimited(timeout time.Duration, maxBytes int64, bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	waitErr := cmd.Wait()
	if readErr != nil || waitErr != nil || int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("tool failed or output exceeded limit")
	}
	return data, nil
}

func extractCBRCoverWithTool(cbrPath string) []byte {
	absPath, err := filepath.Abs(cbrPath)
	if err != nil || strings.HasPrefix(absPath, "-") || strings.HasPrefix(absPath, "@") {
		return nil
	}

	if unrar := findExternalTool(
		[]string{"unrar", "UnRAR.exe"},
		[]string{`C:\Program Files\WinRAR\UnRAR.exe`, `C:\Program Files (x86)\WinRAR\UnRAR.exe`},
	); unrar != "" {
		if out, err := runToolLimited(15*time.Second, 2<<20, unrar, "lb", "--", absPath); err == nil {
			lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")
			if entry := pickBestComicCoverEntry(lines); isSafeArchiveEntry(entry) {
				if img, err := runToolLimited(15*time.Second, 16<<20, unrar, "p", "-inul", "--", absPath, entry); err == nil && validImage(img) {
					return img
				}
			}
		}
	}

	if sz := findExternalTool(
		[]string{"7z", "7z.exe"},
		[]string{`C:\Program Files\7-Zip\7z.exe`, `C:\Program Files (x86)\7-Zip\7z.exe`},
	); sz != "" {
		if out, err := runToolLimited(15*time.Second, 4<<20, sz, "l", "-ba", "-slt", "--", absPath); err == nil {
			var names []string
			for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
				if strings.HasPrefix(line, "Path = ") {
					names = append(names, strings.TrimSpace(strings.TrimPrefix(line, "Path = ")))
				}
			}
			if entry := pickBestComicCoverEntry(names); isSafeArchiveEntry(entry) {
				if img, err := runToolLimited(15*time.Second, 16<<20, sz, "e", "-so", "--", absPath, entry); err == nil && validImage(img) {
					return img
				}
			}
		}
	}

	// Reiner Go-Fallback fuer unkomprimierte (Store) JPEGs in CBR-Dateien
	f, err := os.Open(cbrPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 2<<20)
	n, _ := f.Read(buf)
	data := buf[:n]
	if start := bytes.Index(data, []byte{0xFF, 0xD8, 0xFF}); start >= 0 {
		if end := bytes.Index(data[start+3:], []byte{0xFF, 0xD9}); end > 1024 {
			cand := data[start : start+3+end+2]
			if validImage(cand) {
				return cand
			}
		}
	}
	return nil
}

func resolveCBRCoverCached(bookID, cbrPath string) (string, int64) {
	fiSrc, err := os.Stat(cbrPath)
	if err != nil {
		return "", 0
	}
	cacheFile := filepath.Join(coverDir, "auto_cbr_"+bookID+".img")
	if fiCache, err := os.Stat(cacheFile); err == nil && fiCache.Size() > 100 && !fiCache.ModTime().Before(fiSrc.ModTime()) {
		return cacheFile, fiCache.ModTime().UnixMilli()
	}
	img := extractCBRCoverWithTool(cbrPath)
	if len(img) == 0 {
		return "", 0
	}
	_ = os.MkdirAll(coverDir, 0755)
	tmp := cacheFile + ".tmp"
	if os.WriteFile(tmp, img, 0644) == nil {
		if os.Rename(tmp, cacheFile) != nil {
			_ = os.Remove(tmp)
			_ = os.WriteFile(cacheFile, img, 0644)
		}
		return cacheFile, time.Now().UnixMilli()
	}
	return "", 0
}

// resolveMangaCover laedt das Cover immer aus Band 1 (b.files[0]) – mit Fallback auf Band 2/3.
func resolveMangaCover(b *Book) {
	if b == nil || len(b.files) == 0 || b.coverKind == "custom" {
		return
	}
	maxTry := len(b.files)
	if maxTry > 3 {
		maxTry = 3
	}
	for i := 0; i < maxTry; i++ {
		p := b.files[i]
		ext := strings.ToLower(filepath.Ext(p))
		switch ext {
		case ".cbz":
			if entry, ok := findFirstCBZImage(p); ok {
				b.coverKind = "cbz"
				b.coverRef = fmt.Sprintf("%d|%s", i, entry)
				if fi, err := os.Stat(p); err == nil {
					b.CoverVersion = fi.ModTime().UnixMilli()
				}
				return
			}
		case ".cbr":
			if entry, ok := findFirstCBZImage(p); ok {
				b.coverKind = "cbz"
				b.coverRef = fmt.Sprintf("%d|%s", i, entry)
				if fi, err := os.Stat(p); err == nil {
					b.CoverVersion = fi.ModTime().UnixMilli()
				}
				return
			}
			if cf, ver := resolveCBRCoverCached(b.ID, p); cf != "" {
				b.coverKind = "file"
				b.coverRef = cf
				b.CoverVersion = ver
				return
			}
		case ".epub":
			if i == 0 {
				ce := readMetadata(p)
				if ce.CoverKind != "" && ce.CoverRef != "" {
					b.coverKind = ce.CoverKind
					b.coverRef = ce.CoverRef
					if fi, err := os.Stat(p); err == nil {
						b.CoverVersion = fi.ModTime().UnixMilli()
					}
					return
				}
			}
		}
	}
}
