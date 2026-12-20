package main

import (
	"crypto/sha1"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ---------------- Gruppierung von Hörbüchern ----------------

var (
	// Unterordner, die nur eine Disc / einen Teil enthalten (bewusst ohne book/band/vol).
	reDiscDir = regexp.MustCompile(`(?i)^((cd|disc|disk|side|seite|tape|cassette|teil|part)\s*[-_.]?\s*\d+[a-z]?|\d{1,3})$`)
	// Angehängte Disc-Angaben im Album: " - CD 1", "(Disc 2)", "[Disk 03]".
	reDiscSuffix = regexp.MustCompile(`(?i)(\s*[-–—_,:]\s*|\s*[\(\[]\s*|\s+)(cd|disc|disk)\s*[-_.]?\s*\d+(\s*(of|von|/)\s*\d+)?\s*[\)\]]?\s*$`)
	// Nichtssagende Alben dürfen keine Bücher verbinden.
	reGenericAlbum = regexp.MustCompile(`(?i)^(unknown album|unbekanntes album|audiobook|hörbuch|(cd|disc|disk)\s*\d*)$`)
)

// albumName liefert das Album ohne Disc-Angabe, oder "" wenn es unbrauchbar ist.
func albumName(album string) string {
	a := strings.TrimSpace(reDiscSuffix.ReplaceAllString(album, ""))
	if reGenericAlbum.MatchString(a) {
		return ""
	}
	return a
}

// liftDiscDirs zieht bis zu zwei Disc-Ebenen hoch, aber nie bis zum Bibliotheksordner.
func liftDiscDirs(dir, root string) string {
	for i := 0; i < 2; i++ {
		parent := filepath.Dir(dir)
		if dir == root || parent == root || !reDiscDir.MatchString(filepath.Base(dir)) {
			break
		}
		dir = parent
	}
	return dir
}

// prefixTrackNames stellt Unterordner voran, wenn ein Buch aus mehreren stammt.
func prefixTrackNames(b *Book) {
	common := filepath.Dir(b.files[0])
	mixed := false
	for _, p := range b.files[1:] {
		dir := filepath.Dir(p)
		mixed = mixed || dir != filepath.Dir(b.files[0])
		for {
			r, err := filepath.Rel(common, dir)
			if err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				break
			}
			if filepath.Dir(common) == common {
				break
			}
			common = filepath.Dir(common)
		}
	}
	if !mixed {
		return
	}
	for i, p := range b.files {
		if r, err := filepath.Rel(common, filepath.Dir(p)); err == nil && r != "." {
			r = strings.NewReplacer("/", " - ", "\\", " - ").Replace(r)
			b.Names[i] = r + " - " + filepath.Base(p)
		}
	}
}

var reVolume = regexp.MustCompile(`(?i)\b(?:book|band|buch|vol|volume)\.?\s*(\d+)`)

// separateVolumes erkennt MP4-Dateien, die trotz gleichem Album eigene Bücher
// sind: mehrere mit eigenen Kapiteln, mehrere sehr lange oder verschiedene Bandnummern.
func separateVolumes(idx []int, info func(int) (ext, name string, ce CacheEntry)) bool {
	chaptered, long := 0, 0
	volumes := map[string]bool{}
	for _, i := range idx {
		ext, name, ce := info(i)
		if ext != ".m4b" && ext != ".m4a" {
			continue
		}
		if len(ce.Chapters) > 1 {
			chaptered++
		}
		if ce.Duration > 2.5*3600 {
			long++
		}
		if m := reVolume.FindStringSubmatch(name + " " + ce.Title); m != nil {
			volumes[strings.TrimLeft(m[1], "0")] = true
		}
	}
	return chaptered > 1 || long > 1 || len(volumes) > 1
}

// rescanLibrary liest die Bibliothek ohne den globalen Lock zu halten: Datei-I/O, Parser
// und Aufbau der Bücher laufen auf privaten Kopien. Nur das finale Anwenden der Overrides
// und der Austausch von booksMap/booksList/metaCache passiert kurz unter mu.Lock().
func rescanLibrary() []*Book {
	scanMu.Lock()
	defer scanMu.Unlock()

	mu.RLock()
	folders := append([]string(nil), state.Config.Folders...)
	cache := make(map[string]CacheEntry, len(metaCache))
	for k, v := range metaCache {
		cache[k] = v
	}
	gen0 := coverGen
	mu.RUnlock()

	type foundFile struct {
		folder string
		path   string
		size   int64
		mod    int64
	}
	var allFiles []foundFile
	seenPaths := map[string]bool{}

	for _, dir := range folders {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(absDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				log.Printf("WARNUNG: Pfad uebersprungen (%s): %v", p, err)
				return nil
			}
			if d.IsDir() {
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if mimeTypes[ext] == "" {
				return nil
			}
			if seenPaths[p] {
				return nil
			}
			seenPaths[p] = true
			if fi, err := d.Info(); err == nil {
				allFiles = append(allFiles, foundFile{
					folder: absDir,
					path:   p,
					size:   fi.Size(),
					mod:    fi.ModTime().Unix(),
				})
			}
			return nil
		})
	}

	sort.Slice(allFiles, func(i, j int) bool {
		return naturalKey(allFiles[i].path) < naturalKey(allFiles[j].path)
	})

	newMap := map[string]*Book{}
	list := make([]*Book, 0)
	cacheDirty := false

	// Zuerst die Metadaten aller Dateien lesen, damit auch Kapiteldateien
	// (Album, Dauer) beim Gruppieren berücksichtigt werden.
	metas := make([]CacheEntry, len(allFiles))
	read := 0
	for i, ff := range allFiles {
		p := ff.path
		ce, ok := cache[p]
		// Nur gezielt neu lesen: Audio ohne Album-Feld (Version < 2) und
		// MP4-Dateien, bei denen noch nicht nach Kapiteln gesucht wurde.
		ext := strings.ToLower(filepath.Ext(p))
		mp4 := ext == ".m4b" || ext == ".m4a"
		outdated := (ce.Version < 2 && strings.HasPrefix(mimeTypes[ext], "audio")) || (ce.Version < 4 && ext == ".mp3" && ce.Duration == 0)
		if !ok || outdated || ce.ModTime != ff.mod || ce.Size != ff.size || (mp4 && !ce.ChapScanned && len(ce.Chapters) == 0) {
			ce = readMetadata(p)
			ce.Version = cacheVersion
			ce.ChapScanned = mp4
			ce.ModTime = ff.mod
			ce.Size = ff.size
			cache[p] = ce
			cacheDirty = true
			// Fortschritt zeigen und zwischenspeichern, falls der Scan abbricht.
			if read++; read%250 == 0 {
				fmt.Printf("  Lese Metadaten ... %d / %d\n", i+1, len(allFiles))
				if err := writeJSONAtomic(cachePath, cache); err != nil {
					log.Printf("WARNUNG: Cache konnte nicht gespeichert werden: %v", err)
				}
			}
		}
		metas[i] = ce
	}

	// Manga-Gruppierung:
	// - In dedizierten Manga-Ordnern (z. B. Library/Mangas) werden alle
	//   .cbz/.cbr/.epub/.pdf-Dateien pro Top-Level-Unterordner zu einem Manga zusammengefasst.
	// - In anderen Bibliotheksordnern werden .cbz/.cbr-Dateien pro Unterordner gruppiert.
	n := len(allFiles)
	mangaByFile := make(map[int]string)
	for i, ff := range allFiles {
		if mdir := mangaGroupDir(ff.path, ff.folder); mdir != "" {
			mangaByFile[i] = mdir
		}
	}

	// Pro Datei: Buchordner (ohne Disc-Ebenen) und Album-Schlüssel. Gleiches Album
	// verbindet Dateien nur innerhalb desselben übergeordneten Ordners.
	bookDirs := make([]string, n)
	scopes := make([]string, n)
	albumKeys := make([]string, n)
	dirFiles := map[string][]int{}   // Buchordner -> Audiodateien
	albumFiles := map[string][]int{} // Album-Schlüssel -> Audiodateien
	for i, ff := range allFiles {
		ext := strings.ToLower(filepath.Ext(ff.path))
		bookDirs[i] = filepath.Dir(ff.path)
		if !strings.HasPrefix(mimeTypes[ext], "audio") {
			continue
		}
		bookDirs[i] = liftDiscDirs(bookDirs[i], ff.folder)
		scopes[i] = ff.folder
		if bookDirs[i] != ff.folder {
			scopes[i] = filepath.Dir(bookDirs[i])
			if ext != ".m4b" {
				dirFiles[bookDirs[i]] = append(dirFiles[bookDirs[i]], i)
			}
		}
		if a := albumName(metas[i].Album); a != "" {
			albumKeys[i] = scopes[i] + "|album:" + strings.ToLower(a) + "|" + ext
			albumFiles[albumKeys[i]] = append(albumFiles[albumKeys[i]], i)
		}
	}

	// Kapitel eines Buchs teilen sich Album und Autor. Haben die meisten Dateien
	// verschiedene Werte, ist es eine Sammlung einzelner Titel (z. B. Kurzfassungen).
	mostlyDifferent := func(idx []int, field func(CacheEntry) string, min int) bool {
		values := map[string]bool{}
		for _, i := range idx {
			if v := strings.ToLower(strings.TrimSpace(field(metas[i]))); v != "" {
				values[v] = true
			}
		}
		return len(values) >= min && len(values) > len(idx)/2
	}
	author := func(c CacheEntry) string { return c.Author }
	album := func(c CacheEntry) string { return reDiscSuffix.ReplaceAllString(c.Album, "") }
	single := map[int]bool{} // Dateien, die ein eigenes Buch sind
	markSingle := func(idx []int) {
		for _, i := range idx {
			single[i] = true
		}
	}
	for _, idx := range dirFiles {
		if mostlyDifferent(idx, author, 2) || mostlyDifferent(idx, album, 3) {
			markSingle(idx)
		}
	}
	groups := make([]string, n)
	standalone := map[int]bool{} // eigenständige Bände mit gemeinsamem Reihen-Album
	for k, idx := range albumFiles {
		if separateVolumes(idx, func(i int) (string, string, CacheEntry) {
			p := allFiles[i].path
			if filepath.Dir(p) != bookDirs[i] {
				return "", "", CacheEntry{} // CD-Unterordner sind echte Teile
			}
			return strings.ToLower(filepath.Ext(p)), filepath.Base(p), metas[i]
		}) {
			for _, i := range idx {
				standalone[i] = true
			}
			continue
		}
		if mostlyDifferent(idx, author, 2) {
			markSingle(idx)
			continue
		}
		dirs, authors := map[string]bool{}, map[string]bool{}
		only := ""
		for _, i := range idx {
			dirs[bookDirs[i]] = true
			if a := strings.ToLower(strings.TrimSpace(metas[i].Author)); a != "" {
				authors[a] = true
				only = a
			}
		}
		for _, i := range idx {
			groups[i] = k
			// Über mehrere Ordner zusätzlich nach Autor trennen (leer passt zum einzigen).
			if len(dirs) > 1 {
				a := strings.ToLower(strings.TrimSpace(metas[i].Author))
				if a == "" && len(authors) == 1 {
					a = only
				}
				groups[i] += "|" + a
			}
		}
	}
	groupSize := map[string]int{}
	groupDirs := map[string]map[string]bool{}
	for i, g := range groups {
		if g == "" || single[i] {
			continue
		}
		if groupDirs[g] == nil {
			groupDirs[g] = map[string]bool{}
		}
		groupDirs[g][bookDirs[i]] = true
		groupSize[g]++
	}

	shelfNames := computeShelfNames(folders)
	firstMeta := map[string]CacheEntry{}
	fallbacks := map[string]string{}
	durations := map[string]float64{}
	unknownDuration := map[string]bool{}
	owner := map[string]string{} // ID -> Bibliotheksordner

	for i, ff := range allFiles {
		p := ff.path
		ce := metas[i]
		ext := strings.ToLower(filepath.Ext(p))
		audio := strings.HasPrefix(mimeTypes[ext], "audio")
		key := p
		var keyDir string // der Autor-Fallback ist dessen Elternordner
		fallbackTitle := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
		g, bookDir := groups[i], bookDirs[i]
		name := albumName(ce.Album)
		spanning := len(groupDirs[g]) > 1
		mangaDir := mangaByFile[i]
		switch {
		case mangaDir != "":
			key, keyDir, fallbackTitle = mangaDir, mangaDir, filepath.Base(mangaDir)
		case single[i]:
			keyDir = p
			ce.Album = "" // Sammel-Album nicht als Titel verwenden
		case !audio, standalone[i]:
			keyDir = p
		case spanning: // ein Album über mehrere Ordner
			key, fallbackTitle = g, name
			keyDir = bookDir
			if scopes[i] != ff.folder {
				keyDir = scopes[i]
			}
		case bookDir != ff.folder && ext != ".m4b":
			key, keyDir, fallbackTitle = bookDir, bookDir, filepath.Base(bookDir)
		case g != "" && ext == ".mp3" && bookDir == ff.folder:
			key = "album:" + strings.ToLower(name)
			keyDir, fallbackTitle = key, name
		case groupSize[g] > 1:
			key = bookDir + "|album:" + strings.ToLower(name)
			keyDir, fallbackTitle = bookDir, name
		default:
			keyDir = p
		}

		rel := key
		if !strings.HasPrefix(key, "album:") {
			if r, err := filepath.Rel(ff.folder, key); err == nil {
				rel = r
			}
		}
		id := fmt.Sprintf("%x", sha1.Sum([]byte(rel)))[:12]
		// Gleicher relativer Pfad in zwei Bibliotheken: trotzdem zwei Bücher.
		if o, ok := owner[id]; ok && o != ff.folder {
			id = fmt.Sprintf("%x", sha1.Sum([]byte(ff.folder+"|"+rel)))[:12]
		}
		owner[id] = ff.folder

		if ce.Duration > 0 {
			durations[id] += ce.Duration
		} else {
			unknownDuration[id] = true
		}

		b := newMap[id]
		if b == nil {
			firstMeta[id] = ce
			fallbacks[id] = fallbackTitle

			author := ce.Author
			if author == "" {
				parent := filepath.Dir(keyDir)
				if parent != ff.folder && strings.HasPrefix(parent, ff.folder) {
					cand := filepath.Base(parent)
					if cand != "" && cand != "." && cand != filepath.Base(ff.folder) {
						author = cand
					}
				}
			}

			b = &Book{
				ID:          id,
				Manga:       mangaDir != "",
				Shelf:       shelfNames[ff.folder],
				Author:      author,
				Series:      ce.Series,
				SeriesIndex: ce.SeriesIndex,
				Description: ce.Description,
				Format:      strings.ToUpper(strings.TrimPrefix(ext, ".")),
				Audio:       audio,
				Chapters:    ce.Chapters,
				PartialMD5:  ce.PartialMD5,
				FilenameMD5: ce.FilenameMD5,
				coverKind:   ce.CoverKind,
				coverRef:    ce.CoverRef,
			}

			b.CoverVersion = ff.mod * 1000 // eingebettetes Cover: ändert sich mit der Datei
			customPath := filepath.Join(coverDir, id+".img")
			if fi, err := os.Stat(customPath); err == nil {
				b.coverKind = "custom"
				b.coverRef = customPath
				b.CoverVersion = fi.ModTime().UnixMilli()
			} else if b.coverKind == "" {
				dirs := []string{filepath.Dir(p), bookDir}
				if spanning {
					dirs = append(dirs, scopes[i])
				}
			search:
				for _, dir := range dirs {
					if dir == ff.folder {
						continue
					}
					for _, file := range []string{"cover.jpg", "cover.jpeg", "cover.png", "cover.webp", "folder.jpg", "folder.png"} {
						c := filepath.Join(dir, file)
						if fi, err := os.Stat(c); err == nil {
							b.coverKind, b.coverRef = "file", c
							b.CoverVersion = fi.ModTime().UnixMilli()
							break search
						}
					}
				}
			}

			newMap[id] = b
			list = append(list, b)
		}

		if ff.mod > b.Added {
			b.Added = ff.mod
		}
		b.Size += ff.size
		b.files = append(b.files, p)
		b.Names = append(b.Names, filepath.Base(p))
		b.FileSizes = append(b.FileSizes, ff.size)
		b.FileDurations = append(b.FileDurations, ce.Duration)
	}

	for _, b := range list {
		id := b.ID
		ce := firstMeta[id]
		multi := len(b.files) > 1
		if multi {
			prefixTrackNames(b)
			ce.Album = albumName(ce.Album)
		}

		// Mehrteilige Bücher heißen wie das Album, nicht wie das erste Kapitel.
		first, second := ce.Title, ce.Album
		if multi || strings.EqualFold(filepath.Ext(b.files[0]), ".mp3") {
			first, second = ce.Album, ce.Title
		}
		if multi {
			second = ""
			b.Chapters = nil // Kapitelmarken gelten nur innerhalb einer Datei
		}
		if b.Manga {
			b.Format = "MANGA"
			sortMangaVolumes(b)
			if len(b.files) > 1 {
				for idx, p := range b.files {
					b.Names[idx] = filepath.Base(p)
				}
				prefixTrackNames(b)
			}
			b.Title = fallbacks[id]
			if strings.EqualFold(b.Author, b.Title) || strings.EqualFold(b.Author, b.Shelf) {
				b.Author = ""
			}
			if b.coverKind != "custom" {
				resolveMangaCover(b)
			}
		} else {
			b.Title = first
			if b.coverKind == "" && len(b.files) > 0 && isComicExt(filepath.Ext(b.files[0])) {
				resolveMangaCover(b)
			}
		}
		if b.Title == "" {
			b.Title = second
		}
		if b.Title == "" {
			b.Title = fallbacks[id]
		}
		if !unknownDuration[id] {
			b.Duration = durations[id]
		}
		if !b.Audio || !multi || unknownDuration[id] {
			b.FileDurations = nil
		}

		// Auto-Werte merken; Overrides werden erst beim Austausch (unter Lock) angewendet.
		b.autoTitle, b.autoAuthor, b.autoSeries = b.Title, b.Author, b.Series
		b.autoSeriesIndex, b.autoDescription, b.autoDuration = b.SeriesIndex, b.Description, b.Duration
		b.HasCover = b.coverKind != ""
		if len(b.files) > 0 {
			b.Path = b.files[0]
		}
	}

	if cacheDirty {
		if err := writeJSONAtomic(cachePath, cache); err != nil {
			log.Printf("WARNUNG: Cache konnte nicht gespeichert werden: %v", err)
		}
	}

	// Kurzer kritischer Abschnitt: aktuelle Overrides anwenden, koppeln, austauschen.
	mu.Lock()
	defer mu.Unlock()
	if coverGen != gen0 {
		// Während des Scans wurde ein Cover hochgeladen: eigene Cover erneut prüfen.
		for _, b := range list {
			cp := filepath.Join(coverDir, b.ID+".img")
			if fi, err := os.Stat(cp); err == nil {
				b.coverKind, b.coverRef, b.HasCover = "custom", cp, true
				b.CoverVersion = fi.ModTime().UnixMilli()
			}
		}
	}
	for _, b := range list {
		b.applyOverride(state.Overrides[b.ID])
	}
	pairBooks(list, newMap, state.Overrides)

	booksMap = newMap
	booksList = list
	metaCache = cache
	return list
}

// computeShelfNames liefert pro konfiguriertem Bibliotheksordner einen eindeutigen Kurznamen
// für die Regal-Filterleiste (Basisname; bei Namensgleichheit inkl. Elternordner).
func computeShelfNames(folders []string) map[string]string {
	absList := make([]string, 0, len(folders))
	seen := map[string]bool{}
	baseCount := map[string]int{}
	for _, dir := range folders {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		absDir, err := filepath.Abs(dir)
		if err != nil || seen[absDir] {
			continue
		}
		seen[absDir] = true
		absList = append(absList, absDir)
		baseCount[strings.ToLower(filepath.Base(absDir))]++
	}
	out := make(map[string]string, len(absList))
	for _, absDir := range absList {
		base := filepath.Base(absDir)
		if baseCount[strings.ToLower(base)] > 1 {
			parent := filepath.Base(filepath.Dir(absDir))
			if parent != "" && parent != "." && parent != string(filepath.Separator) {
				base = parent + " / " + base
			}
		}
		out[absDir] = base
	}
	return out
}
