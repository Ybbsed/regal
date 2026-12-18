package main

import (
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

//go:embed skins/*.css
var embeddedSkins embed.FS

type SkinMeta struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Desc          string   `json:"desc"`
	Swatches      []string `json:"swatches"`
	ThemeColor    string   `json:"themeColor"`
	Base          string   `json:"base"`
	DynamicAccent bool     `json:"dynamicAccent"`
	Custom        bool     `json:"custom,omitempty"`
}

var (
	reSkinID     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	reSkinPrefix = regexp.MustCompile(`^\d+[-_]+`)
)

func skinDir() string {
	if rootDir == "" {
		return ""
	}
	return filepath.Join(rootDir, "skins")
}

func parseSkinMeta(id string, css []byte, custom bool) SkinMeta {
	fallbackName := strings.ReplaceAll(reSkinPrefix.ReplaceAllString(id, ""), "-", " ")
	fallbackName = strings.ReplaceAll(fallbackName, "_", " ")
	if len(fallbackName) > 0 {
		fallbackName = strings.ToUpper(fallbackName[:1]) + fallbackName[1:]
	} else {
		fallbackName = id
	}
	m := SkinMeta{
		ID:            id,
		Name:          fallbackName,
		Desc:          "Benutzerdefinierter CSS-Skin",
		Swatches:      []string{"#f4efe4", "#1c1917", "#8b2635"},
		ThemeColor:    "#f4efe4",
		Base:          "light",
		DynamicAccent: false,
		Custom:        custom,
	}

	head := string(css)
	if len(head) > 2048 {
		head = head[:2048]
	}
	head = strings.TrimSpace(strings.TrimPrefix(head, "\ufeff"))
	if !strings.HasPrefix(head, "/*") {
		return m
	}
	end := strings.Index(head, "*/")
	if end < 0 {
		return m
	}
	for _, line := range strings.Split(head[2:end], "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "*"))
		if !strings.HasPrefix(line, "@") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[1:colon]))
		val := strings.TrimSpace(line[colon+1:])
		if val == "" {
			continue
		}
		switch key {
		case "name":
			m.Name = val
		case "desc", "description":
			m.Desc = val
		case "swatches":
			var sw []string
			for _, part := range strings.Split(val, ",") {
				if c := strings.TrimSpace(part); c != "" {
					sw = append(sw, c)
				}
			}
			if len(sw) > 0 {
				m.Swatches = sw
			}
		case "theme-color":
			m.ThemeColor = val
		case "base":
			if strings.EqualFold(val, "dark") {
				m.Base = "dark"
			} else {
				m.Base = "light"
			}
		case "dynamic-accent":
			m.DynamicAccent = strings.EqualFold(val, "true") || val == "1"
		}
	}
	return m
}

func listSkins() []SkinMeta {
	byID := map[string]SkinMeta{}

	if entries, err := fs.ReadDir(embeddedSkins, "skins"); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".css") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			if !reSkinID.MatchString(id) {
				continue
			}
			if data, err := embeddedSkins.ReadFile("skins/" + e.Name()); err == nil {
				byID[id] = parseSkinMeta(id, data, false)
			}
		}
	}

	if dir := skinDir(); dir != "" {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".css") {
					continue
				}
				id := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
				if !reSkinID.MatchString(id) {
					continue
				}
				if data, ok := readLimitedFile(filepath.Join(dir, e.Name()), 1<<20); ok {
					byID[id] = parseSkinMeta(id, data, true)
				}
			}
		}
	}

	out := make([]SkinMeta, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		return naturalKey(out[i].ID) < naturalKey(out[j].ID)
	})
	return out
}

func readLimitedFile(p string, limit int64) ([]byte, bool) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, false
	}
	return data, true
}

func loadSkinCSS(id string) ([]byte, bool) {
	id = strings.TrimSuffix(id, ".css")
	if !reSkinID.MatchString(id) {
		return nil, false
	}
	if dir := skinDir(); dir != "" {
		if data, ok := readLimitedFile(filepath.Join(dir, id+".css"), 1<<20); ok {
			return data, true
		}
	}
	data, err := embeddedSkins.ReadFile("skins/" + id + ".css")
	if err != nil {
		return nil, false
	}
	return data, true
}

func handleAPISkins(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"skins": listSkins()})
}

func handleSkinCSS(w http.ResponseWriter, r *http.Request) {
	data, ok := loadSkinCSS(r.PathValue("id"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}
