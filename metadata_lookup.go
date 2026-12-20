package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type LookupCandidate struct {
	Title       string `json:"title"`
	Author      string `json:"author"`
	Series      string `json:"series,omitempty"`
	SeriesIndex string `json:"seriesIndex,omitempty"`
	Description string `json:"description,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	Source      string `json:"source"`
	Score       int    `json:"score"`
}

type CleanedQuery struct {
	Title       string `json:"title"`
	Author      string `json:"author"`
	Series      string `json:"series"`
	SeriesIndex string `json:"seriesIndex"`
	Query       string `json:"query"`
}

type BatchProposal struct {
	BookID          string `json:"bookId"`
	OldTitle        string `json:"oldTitle"`
	OldAuthor       string `json:"oldAuthor"`
	OldHasCover     bool   `json:"oldHasCover"`
	OldCoverVersion int64  `json:"oldCoverVersion"`
	Title           string `json:"title"`
	Author          string `json:"author"`
	Series          string `json:"series,omitempty"`
	SeriesIndex     string `json:"seriesIndex,omitempty"`
	Description     string `json:"description,omitempty"`
	CoverURL        string `json:"coverUrl,omitempty"`
	Source          string `json:"source"`
	Reason          string `json:"reason"`
	Selected        bool   `json:"selected"`
}

var (
	reLeadNum       = regexp.MustCompile(`^\s*(?:(?:band|teil|buch|book|vol\.?|#)\s*)?0*(\d{1,3}(?:\.\d+)?)\s*[-–—:.)]?\s+(.+)$`)
	reLeadYear      = regexp.MustCompile(`^\s*(?:19|20)\d{2}\s*[-–—:]\s*`)
	reTrailNoise    = regexp.MustCompile(`(?i)\s*[\(\[]\s*(?:read\s+by|narrated\s+by|performed\s+by|unabridged|abridged|retail|epub|azw3|mobi|m4b|mp3|dt\s*\d+|dark\s+tower|\d+\s+(?:short|novella|stor))[^)\]]*[\)\]]?`)
	reFolderAuthor  = regexp.MustCompile(`(?i)\b(?:books?\s*\d+|b[äa]nde|trilog(?:y|ie)|saga|zyklus|series|collection|complete|omnibus|chronicles\s+of|rad\s+der\s+zeit|various\s+authors|unknown|unbekannt)\b`)
	reCommaArticle  = regexp.MustCompile(`(?i)^\s*(.+?),\s*(the|a|an|der|die|das)\s*$`)
	reSeriesInTitle = regexp.MustCompile(`(?i)^(.+?)\s*[\(\[]\s*(.+?)[,;]\s*(?:book|band|teil|buch|vol\.?|#)\s*0*(\d+(?:\.\d+)?)\s*[\)\]]\s*$`)
	reSeriesColon   = regexp.MustCompile(`(?i)^(.+?)[,;]\s*(?:book|band|teil|buch|vol\.?|#)\s*0*(\d+(?:\.\d+)?)\s*:\s*(.+)$`)
	reGermanWords   = regexp.MustCompile(`(?i)\b(?:der|die|das|und|von|im|in|am|für|über|eine|einer|band|teil|hörbuch)\b|[äöüß]`)
	reArtSize       = regexp.MustCompile(`\d+x\d+bb`)

	lookupHTTP = &http.Client{Timeout: 12 * time.Second}
	coverHTTP  = &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if !isAllowedCoverURL(req.URL.String()) {
				return fmt.Errorf("redirect host not allowed: %s", req.URL.Hostname())
			}
			return nil
		},
	}
	lookupCacheMu sync.Mutex
	lookupCache   = map[string]struct {
		at   time.Time
		list []LookupCandidate
	}{}
)

// cleanBookForLookup bereinigt Track-Nummern ("07 The Last Battle"), Jahreszahlen,
// Sprecher-Zusätze und erkennt Reihen-Ordnernamen im Autor-Feld ("Chronicles of Narnia Books 1-7").
func cleanBookForLookup(title, author, series, seriesIdx string) CleanedQuery {
	t, a := strings.TrimSpace(title), strings.TrimSpace(author)
	s, idx := strings.TrimSpace(series), strings.TrimSpace(seriesIdx)

	t = reLeadYear.ReplaceAllString(t, "")
	t = reTrailNoise.ReplaceAllString(t, "")
	t = strings.TrimSpace(strings.Trim(t, "-–—,:;"))
	if m := reCommaArticle.FindStringSubmatch(t); m != nil {
		t = strings.TrimSpace(m[2] + " " + m[1])
	}
	if m := reLeadNum.FindStringSubmatch(t); m != nil {
		if idx == "" {
			idx = m[1]
		}
		t = strings.TrimSpace(m[2])
	}
	if a != "" && reFolderAuthor.MatchString(a) {
		if s == "" {
			cs := regexp.MustCompile(`(?i)\s*(?:books?|b[äa]nde|vol\.?)\s*\d+(?:\s*[-–—]\s*\d+)?\s*$`).ReplaceAllString(a, "")
			cs = strings.TrimSpace(cs)
			if !strings.EqualFold(cs, "unknown") && !strings.EqualFold(cs, "unbekannt") && !strings.EqualFold(cs, "various authors") {
				s = cs
			}
		}
		a = ""
	}
	qParts := []string{t}
	if a != "" {
		qParts = append(qParts, a)
	} else if s != "" {
		qParts = append(qParts, s)
	}
	return CleanedQuery{Title: t, Author: a, Series: s, SeriesIndex: idx, Query: strings.TrimSpace(strings.Join(qParts, " "))}
}

func detectPreferredStore(store, text string) string {
	switch strings.ToLower(strings.TrimSpace(store)) {
	case "de", "at", "ch":
		return "de"
	case "us", "en", "gb":
		return "us"
	}
	if reGermanWords.MatchString(text) {
		return "de"
	}
	return "us"
}

func extractSeriesFromResult(rawTitle string) (cleanT, ser, idx string) {
	t := strings.TrimSpace(rawTitle)
	if m := reSeriesInTitle.FindStringSubmatch(t); m != nil {
		return strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), m[3]
	}
	if m := reSeriesColon.FindStringSubmatch(t); m != nil {
		return strings.TrimSpace(m[3]), strings.TrimSpace(m[1]), m[2]
	}
	return strings.TrimSpace(reTrailNoise.ReplaceAllString(t, "")), "", ""
}

func lookupWords(s string) map[string]bool {
	s = reNonAlnm.ReplaceAllString(strings.ToLower(reBracket.ReplaceAllString(s, " ")), " ")
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		if len(w) > 1 && w != "the" && w != "der" && w != "die" && w != "das" && w != "ein" && w != "eine" && w != "und" && w != "and" && w != "of" && w != "von" {
			out[w] = true
		}
	}
	return out
}

func scoreCandidate(qTitle, qAuthor, qSeries string, cand LookupCandidate) int {
	qw, rw := lookupWords(qTitle), lookupWords(cand.Title)
	if len(qw) == 0 || len(rw) == 0 {
		return 0
	}
	overlap := 0
	for w := range qw {
		if rw[w] {
			overlap++
		}
	}
	if overlap == 0 {
		return 0
	}
	score := overlap*6 + (overlap*10)/len(qw)
	if overlap == len(qw) {
		score += 8
	}
	if qAuthor != "" {
		parts := strings.Fields(strings.ToLower(qAuthor))
		last := parts[len(parts)-1]
		if len(last) > 2 && strings.Contains(strings.ToLower(cand.Author), last) {
			score += 10
		}
	}
	if qSeries != "" && cand.Series != "" {
		csw := lookupWords(cand.Series)
		for w := range lookupWords(qSeries) {
			if csw[w] {
				score += 5
				break
			}
		}
	}
	if cand.CoverURL != "" {
		score += 3
	}
	return score
}

func getLookupCache(key string) ([]LookupCandidate, bool) {
	lookupCacheMu.Lock()
	defer lookupCacheMu.Unlock()
	c, ok := lookupCache[key]
	if !ok || time.Since(c.at) >= 15*time.Minute {
		return nil, false
	}
	return c.list, true
}

func putLookupCache(key string, list []LookupCandidate) {
	lookupCacheMu.Lock()
	lookupCache[key] = struct {
		at   time.Time
		list []LookupCandidate
	}{at: time.Now(), list: list}
	lookupCacheMu.Unlock()
}

func queryITunes(term, media, country string) []LookupCandidate {
	key := "itunes|" + country + "|" + media + "|" + strings.ToLower(term)
	if cached, ok := getLookupCache(key); ok {
		return cached
	}
	v := url.Values{"term": {term}, "country": {country}, "limit": {"8"}}
	if media == "audiobook" || media == "ebook" {
		v.Set("media", media)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://itunes.apple.com/search?"+v.Encode(), nil)
	req.Header.Set("User-Agent", "RegalLibrary/1.0")
	resp, err := lookupHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var parsed struct {
		Results []struct {
			TrackName      string `json:"trackName"`
			CollectionName string `json:"collectionName"`
			ArtistName     string `json:"artistName"`
			Artwork100     string `json:"artworkUrl100"`
			Artwork60      string `json:"artworkUrl60"`
			Description    string `json:"description"`
			LongDesc       string `json:"longDescription"`
		} `json:"results"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed) != nil {
		return nil
	}
	out := make([]LookupCandidate, 0, len(parsed.Results))
	for _, it := range parsed.Results {
		rawT := it.TrackName
		if rawT == "" {
			rawT = it.CollectionName
		}
		if rawT == "" {
			continue
		}
		ct, ser, idx := extractSeriesFromResult(rawT)
		art := it.Artwork100
		if art == "" {
			art = it.Artwork60
		}
		if art != "" {
			art = reArtSize.ReplaceAllString(art, "1000x1000bb")
		}
		desc := it.Description
		if len(it.LongDesc) > len(desc) {
			desc = it.LongDesc
		}
		out = append(out, LookupCandidate{
			Title: ct, Author: strings.TrimSpace(it.ArtistName),
			Series: ser, SeriesIndex: idx, Description: cleanHTML(desc),
			CoverURL: art, Source: "Apple Books (" + strings.ToUpper(country) + ")",
		})
	}
	putLookupCache(key, out)
	return out
}

func queryOpenLibrary(title, author string) []LookupCandidate {
	key := "ol|" + strings.ToLower(title+"|"+author)
	if cached, ok := getLookupCache(key); ok {
		return cached
	}
	v := url.Values{"title": {title}, "limit": {"6"}}
	if author != "" {
		v.Set("author", author)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://openlibrary.org/search.json?"+v.Encode(), nil)
	req.Header.Set("User-Agent", "RegalLibrary/1.0")
	resp, err := lookupHTTP.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var parsed struct {
		Docs []struct {
			Title      string   `json:"title"`
			AuthorName []string `json:"author_name"`
			CoverI     int      `json:"cover_i"`
			Series     []string `json:"series"`
		} `json:"docs"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&parsed) != nil {
		return nil
	}
	out := make([]LookupCandidate, 0, len(parsed.Docs))
	for _, d := range parsed.Docs {
		if d.Title == "" {
			continue
		}
		ct, ser, idx := extractSeriesFromResult(d.Title)
		if ser == "" && len(d.Series) > 0 {
			ser = strings.TrimSpace(d.Series[0])
		}
		cov := ""
		if d.CoverI > 0 {
			cov = fmt.Sprintf("https://covers.openlibrary.org/b/id/%d-L.jpg?default=false", d.CoverI)
		}
		out = append(out, LookupCandidate{
			Title: ct, Author: strings.Join(d.AuthorName, ", "),
			Series: ser, SeriesIndex: idx, CoverURL: cov, Source: "Open Library",
		})
	}
	putLookupCache(key, out)
	return out
}

func searchOnlineMetadata(cleaned CleanedQuery, store, media string) []LookupCandidate {
	primary := detectPreferredStore(store, cleaned.Title+" "+cleaned.Series)
	secondary := "us"
	if primary == "us" {
		secondary = "de"
	}
	term := cleaned.Query
	if term == "" {
		term = cleaned.Title
	}
	if term == "" {
		return nil
	}

	raw := queryITunes(term, media, primary)
	if len(raw) < 3 && cleaned.Title != "" && cleaned.Title != term {
		raw = append(raw, queryITunes(cleaned.Title, media, primary)...)
	}
	if len(raw) < 3 && strings.ToLower(store) == "auto" {
		raw = append(raw, queryITunes(term, media, secondary)...)
	}
	if len(raw) < 3 && cleaned.Title != "" {
		raw = append(raw, queryOpenLibrary(cleaned.Title, cleaned.Author)...)
	}

	seen := map[string]bool{}
	scored := make([]LookupCandidate, 0, len(raw))
	for _, c := range raw {
		sc := scoreCandidate(cleaned.Title, cleaned.Author, cleaned.Series, c)
		if sc < 6 {
			continue
		}
		if c.Series == "" && cleaned.Series != "" {
			c.Series = cleaned.Series
		}
		if c.SeriesIndex == "" && cleaned.SeriesIndex != "" {
			c.SeriesIndex = cleaned.SeriesIndex
		}
		c.Score = sc
		dedup := strings.ToLower(c.Title + "|" + c.Author + "|" + c.Source)
		if !seen[dedup] {
			seen[dedup] = true
			scored = append(scored, c)
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if len(scored) > 10 {
		scored = scored[:10]
	}
	return scored
}

// ---------------- Cover-Inspektion (Graustufen) & Download ----------------

func readBookCoverBytes(b *Book) []byte {
	if b == nil || b.coverKind == "" {
		return nil
	}
	switch b.coverKind {
	case "file", "custom":
		f, err := os.Open(b.coverRef)
		if err != nil {
			return nil
		}
		defer f.Close()
		data, _ := io.ReadAll(io.LimitReader(f, 20<<20))
		return data
	case "cbz":
		return readCBZCoverForBook(b)
	case "epub":
		if len(b.files) > 0 {
			if z, err := zip.OpenReader(b.files[0]); err == nil {
				defer z.Close()
				return readZipFile(z, b.coverRef, 16<<20)
			}
		}
	case "m4b":
		return parseMP4(b.coverRef, true).Cover
	case "mp3":
		_, _, _, _, _, data := parseID3v2(b.coverRef, true)
		return data
	}
	return nil
}

func isGrayscaleBytes(data []byte) bool {
	if len(data) < 32 {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > 40_000_000 {
		return false
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return false
	}
	stepX, stepY := max(1, w/32), max(1, h/32)
	var sumChroma, count, colorful int
	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r32, g32, b32, _ := img.At(x, y).RGBA()
			r, g, b := int(r32>>8), int(g32>>8), int(b32>>8)
			ch := max(r, max(g, b)) - min(r, min(g, b))
			sumChroma += ch
			if ch > 28 {
				colorful++
			}
			count++
		}
	}
	return count > 0 && (float64(sumChroma)/float64(count)) < 14.0 && (float64(colorful)/float64(count)) < 0.08
}

func isAllowedCoverURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "books.googleapis.com" {
		return true
	}
	for _, s := range []string{".mzstatic.com", ".apple.com", ".openlibrary.org", ".archive.org"} {
		if host == strings.TrimPrefix(s, ".") || strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

func downloadRemoteCover(rawURL string) ([]byte, error) {
	if !isAllowedCoverURL(rawURL) {
		return nil, fmt.Errorf("cover host not allowed")
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "RegalLibrary/1.0")
	resp, err := coverHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (10<<20)+1))
	if err != nil || len(data) < 1024 || len(data) > 10<<20 || !validImage(data) {
		return nil, fmt.Errorf("invalid image")
	}
	return data, nil
}

// ---------------- HTTP Handlers ----------------

func handleAPILookupSearch(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	var req struct {
		BookID string `json:"bookId"`
		Query  string `json:"query"`
		Store  string `json:"store"`
		Media  string `json:"media"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var cleaned CleanedQuery
	if b := getBook(req.BookID); b != nil {
		cleaned = cleanBookForLookup(b.Title, b.Author, b.Series, b.SeriesIndex)
		if q := strings.TrimSpace(req.Query); q != "" && q != strings.TrimSpace(b.Title+" "+b.Author) {
			cleaned.Title, cleaned.Author, cleaned.Query = q, "", q
		}
		if req.Media == "" {
			if b.Audio {
				req.Media = "audiobook"
			} else {
				req.Media = "ebook"
			}
		}
	} else {
		cleaned = cleanBookForLookup(strings.TrimSpace(req.Query), "", "", "")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"cleaned": cleaned, "results": searchOnlineMetadata(cleaned, req.Store, req.Media)})
}

func handleAPILookupScan(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	var req struct {
		Mode  string `json:"mode"`
		Query string `json:"query"`
		Store string `json:"store"`
		Limit int    `json:"limit"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if req.Limit <= 0 || req.Limit > 60 {
		req.Limit = 40
	}
	if req.Mode == "" {
		req.Mode = "issues"
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))

	mu.RLock()
	snapshot := append([]*Book(nil), booksList...)
	excludes := effectiveExcludeDirs(state.Config)
	mu.RUnlock()

	type target struct {
		book    *Book
		reasons []string
		needCov bool
		cleaned CleanedQuery
	}
	var targets []target
	scanned, excluded := 0, 0
	for _, b := range snapshot {
		if isBookExcluded(b, excludes) {
			excluded++
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(b.Title+" "+b.Author+" "+b.Series+" "+b.Shelf), q) {
			continue
		}
		scanned++
		cleaned := cleanBookForLookup(b.Title, b.Author, b.Series, b.SeriesIndex)
		var reasons []string
		needCov := false
		if !b.HasCover {
			reasons, needCov = append(reasons, "Cover fehlt"), true
		} else if (req.Mode == "issues" || req.Mode == "covers" || req.Mode == "all") && isGrayscaleBytes(readBookCoverBytes(b)) {
			reasons, needCov = append(reasons, "Graustufen-Cover"), true
		}
		dirtyMeta := cleaned.Title != b.Title || (b.Author != "" && reFolderAuthor.MatchString(b.Author)) || (cleaned.Series != "" && b.Series == "")
		if dirtyMeta {
			reasons = append(reasons, "Titel/Serie/Autor bereinigbar")
		}
		include := (req.Mode == "covers" && needCov) || (req.Mode == "meta" && dirtyMeta) || (req.Mode == "all") || (req.Mode == "issues" && len(reasons) > 0)
		if !include {
			continue
		}
		if req.Mode == "all" {
			needCov = true
		}
		targets = append(targets, target{book: b, reasons: reasons, needCov: needCov, cleaned: cleaned})
		if len(targets) >= req.Limit {
			break
		}
	}

	proposals := make([]BatchProposal, 0, len(targets))
	for _, t := range targets {
		b := t.book
		media := "ebook"
		if b.Audio {
			media = "audiobook"
		}
		hits := searchOnlineMetadata(t.cleaned, req.Store, media)
		prop := BatchProposal{
			BookID: b.ID, OldTitle: b.Title, OldAuthor: b.Author,
			OldHasCover: b.HasCover, OldCoverVersion: b.CoverVersion,
			Title: t.cleaned.Title, Author: t.cleaned.Author,
			Series: t.cleaned.Series, SeriesIndex: t.cleaned.SeriesIndex,
			Reason: strings.Join(t.reasons, " + "), Selected: true,
		}
		if prop.Author == "" {
			prop.Author = b.Author
		}
		if len(hits) > 0 {
			best := hits[0]
			prop.Title = best.Title
			if best.Author != "" {
				prop.Author = best.Author
			}
			if best.Series != "" {
				prop.Series = best.Series
			}
			if best.SeriesIndex != "" {
				prop.SeriesIndex = best.SeriesIndex
			}
			prop.Description = best.Description
			if t.needCov && best.CoverURL != "" {
				prop.CoverURL = best.CoverURL
			}
			prop.Source = best.Source
		} else {
			if prop.Title == b.Title && prop.Author == b.Author && prop.Series == b.Series {
				continue
			}
			prop.Source = "Lokale Bereinigung"
		}
		proposals = append(proposals, prop)
		time.Sleep(180 * time.Millisecond)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"scanned": scanned, "excluded": excluded, "items": proposals})
}

// repairBooksLocked klont die Buchliste vor dem Re-Pairing, damit bestehende
// Snapshots paralleler Leser (OPDS, BookBridge, Duplikate) niemals mutiert werden.
func repairBooksLocked() {
	newList := make([]*Book, len(booksList))
	newMap := make(map[string]*Book, len(booksList))
	for i, b := range booksList {
		c := *b
		newList[i] = &c
		newMap[c.ID] = &c
	}
	pairBooks(newList, newMap, state.Overrides)
	booksList = newList
	booksMap = newMap
}

func handleAPILookupApply(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	var req struct {
		Items []struct {
			BookID      string  `json:"bookId"`
			Title       *string `json:"title"`
			Author      *string `json:"author"`
			Series      *string `json:"series"`
			SeriesIndex *string `json:"seriesIndex"`
			Description *string `json:"description"`
			CoverURL    string  `json:"coverUrl"`
		} `json:"items"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 512<<10)).Decode(&req) != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	downloaded := map[string][]byte{}
	for _, it := range req.Items {
		if it.CoverURL != "" && getBook(it.BookID) != nil {
			if img, err := downloadRemoteCover(it.CoverURL); err == nil {
				downloaded[it.BookID] = img
			}
		}
	}

	applied, covers := 0, 0
	mu.Lock()
	for _, it := range req.Items {
		old := booksMap[it.BookID]
		if old == nil {
			continue
		}
		nb := *old
		ov := state.Overrides[it.BookID]
		if it.Title != nil {
			t := strings.TrimSpace(*it.Title)
			if t == "" || t == nb.autoTitle {
				ov.Title, nb.Title = nil, nb.autoTitle
			} else {
				ov.Title, nb.Title = &t, t
			}
		}
		setStrField(it.Author, nb.autoAuthor, &ov.Author, &nb.Author)
		setStrField(it.Series, nb.autoSeries, &ov.Series, &nb.Series)
		setStrField(it.SeriesIndex, nb.autoSeriesIndex, &ov.SeriesIndex, &nb.SeriesIndex)
		setStrField(it.Description, nb.autoDescription, &ov.Description, &nb.Description)
		if img, ok := downloaded[it.BookID]; ok {
			_ = os.MkdirAll(coverDir, 0755)
			dst := filepath.Join(coverDir, it.BookID+".img")
			tmp := dst + ".tmp"
			if os.WriteFile(tmp, img, 0644) == nil {
				if replaceFileAtomic(tmp, dst) != nil {
					_ = os.Remove(tmp)
					_ = os.WriteFile(dst, img, 0644)
				}
				coverGen++
				nb.coverKind, nb.coverRef, nb.HasCover, nb.CoverVersion = "custom", dst, true, time.Now().UnixMilli()
				covers++
			}
		}
		nb.normTitle = normalizeTitle(nb.Title)
		if ov == (MetaOverride{}) {
			delete(state.Overrides, it.BookID)
		} else {
			state.Overrides[it.BookID] = ov
		}
		replaceBookLocked(&nb)
		applied++
	}
	if applied > 0 {
		repairBooksLocked()
		saveStateLocked()
	}
	mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"applied": applied, "covers": covers})
}
