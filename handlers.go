package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func extractHostname(hostHeader string) string {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		return strings.ToLower(strings.Trim(host, "[]"))
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

func isAllowedHost(hostHeader string) bool {
	h := extractHostname(hostHeader)
	if h == "" {
		return false
	}
	if h == "localhost" || net.ParseIP(h) != nil {
		return true
	}
	for _, extra := range strings.Split(os.Getenv("REGAL_ALLOWED_HOSTS"), ",") {
		if e := strings.ToLower(strings.TrimSpace(extra)); e != "" && h == e {
			return true
		}
	}
	return false
}

// hostGuard verhindert DNS-Rebinding: erlaubt nur localhost, direkte IPs (LAN/VPN)
// sowie explizit ueber REGAL_ALLOWED_HOSTS freigegebene Hostnamen.
func hostGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedHost(r.Host) {
			http.Error(w, "forbidden: invalid host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// csrfGuard blockiert mutierende /api/*-Aufrufe fremder Origins (CSRF). Same-Origin
// (Origin/Referer-Host == Host-Header) und Clients ohne Origin/Referer (curl) sind erlaubt.
func csrfGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
			if strings.HasPrefix(r.URL.Path, "/api/") && !sameOrigin(r) {
				http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return false
		}
	}
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" {
		return true
	}
	if src == "null" {
		return false
	}
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// ---------------- HTTP Handlers ----------------

func handleCover(w http.ResponseWriter, r *http.Request) {
	b := getBook(r.PathValue("id"))
	if b == nil || b.coverKind == "" {
		http.NotFound(w, r)
		return
	}
	var data []byte
	switch b.coverKind {
	case "file", "custom":
		f, err := os.Open(b.coverRef)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		data, _ = io.ReadAll(io.LimitReader(f, 20<<20))
		f.Close()
	case "cbz":
		if data := readCBZCoverForBook(b); len(data) > 0 {
			serveImage(w, r, data, time.UnixMilli(b.CoverVersion))
			return
		}
	case "epub":
		z, err := zip.OpenReader(b.files[0])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		data = readZipFile(z, b.coverRef, 16<<20)
		z.Close()
	case "m4b":
		data = parseMP4(b.coverRef, true).Cover
	case "mp3":
		_, _, _, _, _, data = parseID3v2(b.coverRef, true)
	}
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	var mod time.Time
	if b.CoverVersion > 0 {
		mod = time.UnixMilli(b.CoverVersion)
	}
	serveImage(w, r, data, mod)
}

func handleFile(w http.ResponseWriter, r *http.Request) {
	b := getBook(r.PathValue("id"))
	n, err := strconv.Atoi(r.PathValue("n"))
	if b == nil || err != nil || n < 0 || n >= len(b.files) {
		http.NotFound(w, r)
		return
	}
	mt := mimeTypes[strings.ToLower(filepath.Ext(b.files[n]))]
	if mt == "" {
		mt = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mt)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Query().Has("dl") || !strings.HasPrefix(mt, "audio/") {
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(b.Names[n]))
	}
	http.ServeFile(w, r, b.files[n])
}

// writeStateJSON liefert den In-Memory-Stand (ohne Scan). Passwort/Hash werden nie ausgeliefert.
func writeStateJSON(w http.ResponseWriter) {
	ip := localIP()
	mu.RLock()
	list := booksList
	if list == nil {
		list = make([]*Book, 0)
	}
	buf, err := json.Marshal(map[string]any{
		"books":     list,
		"pos":       state.Pos,
		"bookmarks": state.Bookmarks,
		"kosync":    state.KOSync,
		"config": publicConfig{
			Folders:     append([]string(nil), state.Config.Folders...),
			SyncUser:    state.Config.SyncUser,
			HasSyncPass: state.Config.SyncPassHash != "",
			ExcludeDirs: effectiveExcludeDirs(state.Config),
		},
		"lanIP": ip,
	})
	mu.RUnlock()
	if err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf)
}

func handleAPIState(w http.ResponseWriter, r *http.Request) {
	writeStateJSON(w)
}

// handleAPIPosAll liefert nur die Positionen (klein; fürs Abgleichen beim Zurückkehren in die App).
func handleAPIPosAll(w http.ResponseWriter, r *http.Request) {
	mu.RLock()
	buf, err := json.Marshal(map[string]any{"pos": state.Pos})
	mu.RUnlock()
	if err != nil {
		http.Error(w, "encode failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(buf)
}

func handleAPIRescan(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	rescanLibrary()
	writeStateJSON(w)
}

func handleAPIPos(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var p Pos
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&p); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if booksMap[id] == nil {
		http.NotFound(w, r)
		return
	}
	if p.At == 0 {
		p.At = time.Now().UnixMilli()
	}
	state.Pos[id] = p
	schedulePosFlushLocked() // gebündelt auf Platte schreiben (3 s Ruhe, max. 15 s)
	w.WriteHeader(http.StatusOK)
}

// setStrField übernimmt einen Override; entspricht der Wert dem Auto-Wert, wird kein Override gespeichert.
func setStrField(in *string, auto string, ov **string, dst *string) {
	if in == nil {
		return
	}
	v := strings.TrimSpace(*in)
	if v == auto {
		*ov, *dst = nil, auto
		return
	}
	*ov, *dst = &v, v
}

func handleAPIMeta(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Title       *string  `json:"title"`
		Author      *string  `json:"author"`
		Series      *string  `json:"series"`
		SeriesIndex *string  `json:"seriesIndex"`
		Description *string  `json:"description"`
		Duration    *float64 `json:"duration"`
		Speed       *float64 `json:"speed"`
		PairedID    *string  `json:"pairedId"`
		Finished    *bool    `json:"finished"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	mu.Lock()
	old := booksMap[id]
	if old == nil {
		mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if body.PairedID != nil && *body.PairedID != "" {
		if *body.PairedID == id || booksMap[*body.PairedID] == nil {
			mu.Unlock()
			http.Error(w, "unknown pairedId", http.StatusBadRequest)
			return
		}
	}

	// Copy-on-Write: veröffentlichte Books werden nie verändert, nur ersetzt.
	nb := *old
	ov := state.Overrides[id]

	if body.Title != nil {
		t := strings.TrimSpace(*body.Title)
		if t == "" || t == nb.autoTitle {
			ov.Title, nb.Title = nil, nb.autoTitle // leer = zurück auf Tag-/Dateiname
		} else {
			ov.Title, nb.Title = &t, t
		}
	}
	setStrField(body.Author, nb.autoAuthor, &ov.Author, &nb.Author)
	setStrField(body.Series, nb.autoSeries, &ov.Series, &nb.Series)
	setStrField(body.SeriesIndex, nb.autoSeriesIndex, &ov.SeriesIndex, &nb.SeriesIndex)
	setStrField(body.Description, nb.autoDescription, &ov.Description, &nb.Description)
	if body.Duration != nil && *body.Duration > 0 {
		ov.Duration = *body.Duration
		if nb.autoDuration == 0 {
			nb.Duration = *body.Duration
		}
	}
	if body.Speed != nil {
		s := *body.Speed
		if s <= 0 {
			ov.Speed, nb.Speed = 0, 0
		} else {
			if s < 0.5 {
				s = 0.5
			} else if s > 3.0 {
				s = 3.0
			}
			ov.Speed, nb.Speed = s, s
		}
	}

	if body.PairedID != nil {
		newPair := *body.PairedID
		setExplicit := func(oid, val string) {
			oo := state.Overrides[oid]
			v := val
			oo.PairedID = &v
			state.Overrides[oid] = oo
		}
		// Löst ein Buch von seinem bisherigen Partner und markiert es als bewusst entkoppelt.
		detach := func(oid string) {
			if ob := booksMap[oid]; ob != nil {
				c := *ob
				c.PairedID = ""
				replaceBookLocked(&c)
			}
			setExplicit(oid, "")
		}
		if old.PairedID != "" && old.PairedID != newPair {
			detach(old.PairedID)
		}
		if newPair != "" {
			if t := booksMap[newPair]; t.PairedID != "" && t.PairedID != id {
				detach(t.PairedID)
			}
			tc := *booksMap[newPair]
			tc.PairedID = id
			replaceBookLocked(&tc)
			setExplicit(newPair, id)
		}
		v := newPair
		ov.PairedID, nb.PairedID = &v, newPair
	}

	if body.Finished != nil {
		p := state.Pos[id]
		p.Finished = *body.Finished
		if *body.Finished {
			p.P = 1
		}
		p.At = time.Now().UnixMilli()
		state.Pos[id] = p
	}

	nb.normTitle = normalizeTitle(nb.Title)
	if ov == (MetaOverride{}) {
		delete(state.Overrides, id)
	} else {
		state.Overrides[id] = ov
	}
	replaceBookLocked(&nb)
	saveStateLocked()
	mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&nb)
}

func handleAPICoverUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if getBook(id) == nil {
		http.NotFound(w, r)
		return
	}
	const maxCover = 10 << 20
	data, err := io.ReadAll(io.LimitReader(r.Body, maxCover+1))
	if err != nil || len(data) < 32 {
		http.Error(w, "invalid image", http.StatusBadRequest)
		return
	}
	if len(data) > maxCover {
		http.Error(w, "image too large (max 10 MB)", http.StatusRequestEntityTooLarge)
		return
	}
	if !validImage(data) {
		http.Error(w, "only JPEG, PNG, WebP or GIF images are accepted", http.StatusBadRequest)
		return
	}
	_ = os.MkdirAll(coverDir, 0755)
	dst := filepath.Join(coverDir, id+".img")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmp, dst); err != nil { // Windows: Ziel evtl. gerade geöffnet
		_ = os.Remove(tmp)
		if err := os.WriteFile(dst, data, 0644); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	ver := time.Now().UnixMilli()
	mu.Lock()
	coverGen++
	if old := booksMap[id]; old != nil {
		nb := *old
		nb.coverKind, nb.coverRef, nb.HasCover, nb.CoverVersion = "custom", dst, true, ver
		replaceBookLocked(&nb)
	}
	mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int64{"coverVersion": ver})
}

func handleAPIBookmarks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if getBook(id) == nil {
		http.NotFound(w, r)
		return
	}
	var req struct {
		Action string  `json:"action"`
		BMID   string  `json:"id"`
		Track  int     `json:"track"`
		Time   float64 `json:"time"`
		Note   string  `json:"note"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	mu.Lock()
	defer mu.Unlock()
	if req.Action == "delete" {
		list := state.Bookmarks[id]
		out := list[:0]
		for _, bm := range list {
			if bm.ID != req.BMID {
				out = append(out, bm)
			}
		}
		state.Bookmarks[id] = out
	} else {
		bm := Bookmark{
			ID:      fmt.Sprintf("%d", time.Now().UnixNano()),
			Track:   req.Track,
			Time:    req.Time,
			Note:    strings.TrimSpace(req.Note),
			Created: time.Now().UnixMilli(),
		}
		state.Bookmarks[id] = append([]Bookmark{bm}, state.Bookmarks[id]...)
	}
	saveStateLocked()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(state.Bookmarks[id])
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func handleAPIConfig(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	var in struct {
		Folders     []string `json:"folders"`
		SyncUser    string   `json:"syncUser"`
		SyncPass    string   `json:"syncPass"`
		ExcludeDirs []string `json:"excludeDirs"` // nil = unverändert
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&in); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var cleaned []string
	for _, f := range in.Folders {
		f = strings.Trim(strings.TrimSpace(f), "\"'")
		if f != "" {
			cleaned = append(cleaned, filepath.Clean(f))
		}
	}
	if len(cleaned) == 0 {
		defaultLib := filepath.Join(rootDir, "Bibliothek")
		_ = os.MkdirAll(defaultLib, 0755)
		cleaned = []string{defaultLib}
	} else {
		for _, f := range cleaned {
			fi, err := os.Stat(f)
			if err != nil || !fi.IsDir() {
				http.Error(w, fmt.Sprintf("Ordner existiert nicht: %s", f), http.StatusBadRequest)
				return
			}
		}
	}
	user := strings.TrimSpace(in.SyncUser)
	if user == "" {
		user = "regal"
	}

	mu.Lock()
	foldersChanged := !equalStrings(state.Config.Folders, cleaned)
	state.Config.Folders = cleaned
	if in.ExcludeDirs != nil {
		ex := make([]string, 0, len(in.ExcludeDirs))
		for _, d := range in.ExcludeDirs {
			if d = strings.TrimSpace(d); d != "" {
				ex = append(ex, d)
			}
		}
		state.Config.ExcludeDirs = ex
	}
	state.Config.SyncUser = user
	if p := strings.TrimSpace(in.SyncPass); p != "" {
		state.Config.SyncPassHash = hashSyncPass(p)
	}
	saveStateLocked()
	mu.Unlock()

	if foldersChanged {
		rescanLibrary()
	}
	writeStateJSON(w)
}

func handleAPIUpload(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "nur lokal am PC verfuegbar", http.StatusForbidden)
		return
	}
	const maxUploadSize = 512 << 20 // 512 MB
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "upload too large (max 512 MB)", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "upload failed", http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	mu.RLock()
	baseDir := filepath.Join(rootDir, "Bibliothek")
	if len(state.Config.Folders) > 0 {
		baseDir = state.Config.Folders[0]
	}
	mu.RUnlock()

	targetDir := baseDir
	if raw := r.FormValue("folder"); strings.TrimSpace(raw) != "" {
		sub := strings.Map(func(c rune) rune {
			switch {
			case c < 32 || c == 127:
				return -1
			case strings.ContainsRune(`<>:"/\|?*`, c):
				return '_'
			}
			return c
		}, raw)
		sub = strings.Trim(strings.TrimSpace(sub), ". ")
		if len([]rune(sub)) > 120 {
			sub = strings.TrimSpace(string([]rune(sub)[:120]))
		}
		if sub == "" || sub == "." || sub == ".." {
			http.Error(w, "invalid folder name", http.StatusBadRequest)
			return
		}
		targetDir = filepath.Join(baseDir, sub)
		rel, err := filepath.Rel(baseDir, targetDir)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			http.Error(w, "invalid folder name", http.StatusBadRequest)
			return
		}
	}
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		http.Error(w, "cannot create folder", http.StatusInternalServerError)
		return
	}

	saved := 0
	for _, fh := range r.MultipartForm.File["files"] {
		name := cleanFileName(fh.Filename)
		if name == "" || mimeTypes[strings.ToLower(filepath.Ext(name))] == "" {
			continue
		}
		src, err := fh.Open()
		if err != nil {
			continue
		}
		dst, final := createUnique(targetDir, name)
		if dst == nil {
			src.Close()
			continue
		}
		if _, err := io.Copy(dst, src); err != nil {
			dst.Close()
			_ = os.Remove(final)
		} else if err := dst.Close(); err != nil {
			_ = os.Remove(final)
		} else {
			saved++
		}
		src.Close()
	}
	if saved > 0 {
		rescanLibrary()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"saved": saved})
}

// createUnique legt dir/name neu an und überschreibt nie: bei Kollision "name (1).ext", "name (2).ext", ...
func createUnique(dir, name string) (*os.File, string) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		cand := name
		if i > 0 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		full := filepath.Join(dir, cand)
		f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err == nil {
			return f, full
		}
		if !os.IsExist(err) {
			return nil, ""
		}
	}
	return nil, ""
}

// ---------------- PWA Assets ----------------

func handleManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	fmt.Fprint(w, `{
  "name": "Regal",
  "short_name": "Regal",
  "start_url": "/",
  "display": "standalone",
  "background_color": "#09090b",
  "theme_color": "#09090b",
  "icons": [{"src": "/icon.svg", "sizes": "any", "type": "image/svg+xml"}]
}`)
}

func handleIconSVG(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	fmt.Fprint(w, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><rect width="512" height="512" rx="112" fill="#111114"/><path d="M148 124h64v264h-64zM232 152h60v236h-60zM312 132l58 14-46 242-58-14z" fill="#f4f4f5"/></svg>`)
}
