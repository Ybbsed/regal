package main

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

type Chapter struct {
	Title string  `json:"title"`
	Start float64 `json:"start"`
}

type Book struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Author        string    `json:"author"`
	Series        string    `json:"series,omitempty"`
	SeriesIndex   string    `json:"seriesIndex,omitempty"`
	Description   string    `json:"description,omitempty"`
	Format        string    `json:"format"`
	Audio         bool      `json:"audio"`
	Manga         bool      `json:"manga,omitempty"`
	Added         int64     `json:"added"`
	Size          int64     `json:"size"`
	Duration      float64   `json:"duration,omitempty"`
	HasCover      bool      `json:"hasCover"`
	Names         []string  `json:"names"`
	FileSizes     []int64   `json:"fileSizes,omitempty"`
	FileDurations []float64 `json:"fileDurations,omitempty"`
	Shelf         string    `json:"shelf,omitempty"`
	Speed         float64   `json:"speed,omitempty"`
	Chapters      []Chapter `json:"chapters,omitempty"`
	PairedID      string    `json:"pairedId,omitempty"`
	PartialMD5    string    `json:"partialMd5,omitempty"`
	FilenameMD5   string    `json:"filenameMd5,omitempty"`
	// CoverVersion ändert sich mit jedem neuen Cover (Cache-Busting im Browser).
	CoverVersion int64  `json:"coverVersion,omitempty"`
	Path         string `json:"path,omitempty"`

	files     []string
	coverKind string // "file", "epub", "mp3", "m4b", "custom"
	coverRef  string
	normTitle string

	// Automatisch ermittelte Werte (vor Overrides) – Basis für "zurück auf Auto".
	autoTitle       string
	autoAuthor      string
	autoSeries      string
	autoSeriesIndex string
	autoDescription string
	autoDuration    float64
}

type Pos struct {
	Track    int     `json:"track"`
	Time     float64 `json:"time"`
	P        float64 `json:"p"`
	At       int64   `json:"at"`
	Finished bool    `json:"finished,omitempty"`
	Source   string  `json:"source,omitempty"`
}

type Bookmark struct {
	ID      string  `json:"id"`
	Track   int     `json:"track"`
	Time    float64 `json:"time"`
	Note    string  `json:"note"`
	Created int64   `json:"created"`
}

// MetaOverride: nil = nicht überschrieben, Zeiger auf "" = bewusst geleert
// (bei PairedID: bewusst entkoppelt, kein Auto-Pairing). Alte Dateien ohne
// leere Strings bleiben kompatibel (fehlendes Feld = nil).
type MetaOverride struct {
	Title       *string `json:"title,omitempty"`
	Author      *string `json:"author,omitempty"`
	Series      *string `json:"series,omitempty"`
	SeriesIndex *string `json:"seriesIndex,omitempty"`
	Description *string `json:"description,omitempty"`
	Duration    float64 `json:"duration,omitempty"`
	Speed       float64 `json:"speed,omitempty"`
	PairedID    *string `json:"pairedId,omitempty"`
}

type KOSyncEntry struct {
	Document   string  `json:"document"`
	Progress   string  `json:"progress"`
	Percentage float64 `json:"percentage"`
	Device     string  `json:"device"`
	DeviceID   string  `json:"device_id"`
	Timestamp  int64   `json:"timestamp"`
}

type Config struct {
	Folders  []string `json:"folders"`
	SyncUser string   `json:"syncUser"`
	// SyncPass ist veraltet (Klartext) und wird beim Start nach SyncPassHash migriert.
	SyncPass string `json:"syncPass,omitempty"`
	// SyncPassHash = sha256(md5Hex(Passwort)) – nie an das Frontend ausliefern.
	SyncPassHash string   `json:"syncPassHash,omitempty"`
	ExcludeDirs  []string `json:"excludeDirs"`
}

// publicConfig ist die Config-Sicht fürs Frontend (ohne Passwort bzw. Hash).
type publicConfig struct {
	Folders     []string `json:"folders"`
	SyncUser    string   `json:"syncUser"`
	HasSyncPass bool     `json:"hasSyncPass"`
	ExcludeDirs []string `json:"excludeDirs"`
}

type AppState struct {
	Config    Config                  `json:"config"`
	Pos       map[string]Pos          `json:"pos"`
	Bookmarks map[string][]Bookmark   `json:"bookmarks"`
	Overrides map[string]MetaOverride `json:"overrides"`
	KOSync    map[string]KOSyncEntry  `json:"kosync"`
}

// cacheVersion erhöhen, sobald sich die gecachten Metadaten ändern.
const cacheVersion = 4

type CacheEntry struct {
	ChapScanned bool      `json:"chapScanned,omitempty"` // QuickTime-Kapitel gesucht
	Version     int       `json:"version"`
	Album       string    `json:"album"`
	ModTime     int64     `json:"modTime"`
	Size        int64     `json:"size"`
	Title       string    `json:"title"`
	Author      string    `json:"author"`
	Series      string    `json:"series"`
	SeriesIndex string    `json:"seriesIndex"`
	Description string    `json:"description"`
	Duration    float64   `json:"duration"`
	Chapters    []Chapter `json:"chapters"`
	CoverKind   string    `json:"coverKind"`
	CoverRef    string    `json:"coverRef"`
	PartialMD5  string    `json:"partialMd5"`
	FilenameMD5 string    `json:"filenameMd5"`
}

var (
	rootDir   string
	dataPath  string
	cachePath string
	coverDir  string

	mu        sync.RWMutex // schützt state, booksMap, booksList, metaCache, coverGen, posDirty
	scanMu    sync.Mutex   // serialisiert Bibliotheks-Scans
	booksMap  = map[string]*Book{}
	booksList = []*Book{}
	metaCache = map[string]CacheEntry{}
	coverGen  uint64 // wird bei Cover-Upload erhöht (Scan erkennt Uploads während des Laufs)

	posDirty      bool
	posDirtySince time.Time
	flushTimer    *time.Timer

	state = AppState{
		Config:    Config{SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}

	mimeTypes = map[string]string{
		".epub": "application/epub+zip",
		".pdf":  "application/pdf",
		".mobi": "application/x-mobipocket-ebook",
		".azw3": "application/vnd.amazon.ebook",
		".cbz":  "application/vnd.comicbook+zip",
		".cbr":  "application/vnd.comicbook-rar",
		".fb2":  "application/fb2+xml",
		".mp3":  "audio/mpeg",
		".m4a":  "audio/mp4",
		".m4b":  "audio/mp4",
		".ogg":  "audio/ogg",
		".opus": "audio/ogg",
		".flac": "audio/flac",
	}

	reDigits  = regexp.MustCompile(`\d+`)
	reHTML    = regexp.MustCompile(`<[^>]*>`)
	reNonAlnm = regexp.MustCompile(`[^a-z0-9äöüß]+`)
	reBracket = regexp.MustCompile(`[\(\[\{][^)\]\}]*[\)\]\}]`)
)

// ---------------- Helpers ----------------

func naturalKey(s string) string {
	return reDigits.ReplaceAllStringFunc(strings.ToLower(s), func(d string) string {
		if len(d) > 10 {
			return d
		}
		return fmt.Sprintf("%010s", d)
	})
}

func normalizeTitle(s string) string {
	s = strings.ToLower(s)
	s = reBracket.ReplaceAllString(s, " ")
	for _, noise := range []string{"unabridged", "ungekürzt", "ungekuerzt", "hörbuch", "hoerbuch", "audiobook", "edition"} {
		s = strings.ReplaceAll(s, noise, " ")
	}
	s = reNonAlnm.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

func cleanHTML(s string) string {
	s = reHTML.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// Exakte Implementierung von KOReaders util.partialMD5 (12x 1 KiB Samples)
func computeKOReaderPartialMD5(filePath string) string {
	f, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := md5.New()
	buf := make([]byte, 1024)
	offsets := []int64{
		0,
		1024,
		4096,
		16384,
		65536,
		262144,
		1048576,
		4194304,
		16777216,
		67108864,
		268435456,
		1073741824,
	}
	for _, off := range offsets {
		if _, err := f.Seek(off, io.SeekStart); err != nil {
			break
		}
		n, err := io.ReadFull(f, buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sniffImage erkennt nur Formate, die wir als Cover akzeptieren (kein SVG/HTML).
func sniffImage(data []byte) (string, bool) {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", true
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", true
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif", true
	case len(data) >= 16 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		switch string(data[12:16]) {
		case "VP8 ", "VP8L", "VP8X":
			return "image/webp", true
		}
	}
	return "", false
}

// detectImageMIME liefert immer einen Bild-MIME-Type (Fallback JPEG), nie text/html.
func detectImageMIME(data []byte) string {
	if mt, ok := sniffImage(data); ok {
		return mt
	}
	return "image/jpeg"
}

// validImage prüft, ob data ein dekodierbares JPEG/PNG/GIF bzw. ein gültiger WebP-Container ist.
func validImage(data []byte) bool {
	mt, ok := sniffImage(data)
	if !ok {
		return false
	}
	if mt == "image/webp" {
		return true
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width > 0 && cfg.Height > 0 && cfg.Width*cfg.Height <= 120_000_000
}

// serveImage liefert Bilddaten mit explizitem Content-Type und nosniff (Range/304 inklusive).
func serveImage(w http.ResponseWriter, r *http.Request, data []byte, mod time.Time) {
	w.Header().Set("Content-Type", detectImageMIME(data))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeContent(w, r, "", mod, bytes.NewReader(data))
}

func localIP() string {
	if c, err := net.Dial("udp", "192.0.2.1:80"); err == nil {
		defer c.Close()
		if addr, ok := c.LocalAddr().(*net.UDPAddr); ok {
			return addr.IP.String()
		}
	}
	return "127.0.0.1"
}

// cleanFileName entfernt Pfadanteile, Steuer- und unter Windows ungültige Zeichen.
func cleanFileName(name string) string {
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 32 || r == 127:
			return -1
		case strings.ContainsRune(`<>:"|?*`, r):
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(strings.TrimSpace(name), ". ")
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return name
}
