package main

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---------------- OPDS Catalog for KOReader ----------------

func escXML(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeOPDSHeader(w http.ResponseWriter, id, title string) {
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom" xmlns:opds="http://opds-spec.org/2010/catalog">
<id>%s</id><title>%s</title><updated>%s</updated>
<link rel="start" href="/opds" type="application/atom+xml;profile=opds-catalog;kind=navigation"/>
<link rel="search" href="/opds/opensearch.xml" type="application/opensearchdescription+xml" title="Regal Suche"/>`,
		escXML(id), escXML(title), time.Now().UTC().Format(time.RFC3339))
}

func writeOPDSBookEntries(w http.ResponseWriter, list []*Book) {
	for _, b := range list {
		if b.Audio || len(b.files) == 0 {
			continue
		}
		ext := strings.ToLower(filepath.Ext(b.files[0]))
		fmt.Fprintf(w, `<entry><id>%s</id><title>%s</title><author><name>%s</name></author><updated>%s</updated>`,
			escXML("urn:regal:"+b.ID), escXML(b.Title), escXML(b.Author), time.Unix(b.Added, 0).UTC().Format(time.RFC3339))
		if b.Description != "" {
			fmt.Fprintf(w, `<summary type="text">%s</summary>`, escXML(b.Description))
		}
		// url.PathEscape lässt "&" stehen – daher das ganze Attribut XML-escapen.
		fmt.Fprintf(w, `<link rel="http://opds-spec.org/acquisition" type="%s" href="%s"/>`,
			escXML(mimeTypes[ext]), escXML("/file/"+b.ID+"/0/"+url.PathEscape(b.Names[0])))
		if b.HasCover {
			cover := escXML(fmt.Sprintf("/cover/%s?v=%d", b.ID, b.CoverVersion))
			fmt.Fprintf(w, `<link rel="http://opds-spec.org/image" type="image/jpeg" href="%s"/>`, cover)
			fmt.Fprintf(w, `<link rel="http://opds-spec.org/image/thumbnail" type="image/jpeg" href="%s"/>`, cover)
		}
		fmt.Fprint(w, `</entry>`)
	}
}

func handleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	writeOPDSHeader(w, "urn:regal:root", "Regal Bibliothek")
	nav := []struct{ id, title, href, desc string }{
		{"recent", "Neu hinzugefügt", "/opds/recent", "Zuletzt hinzugefügte E-Books"},
		{"all", "Alle Bücher (A–Z)", "/opds/all", "Kompletter E-Book-Katalog"},
		{"authors", "Nach Autor", "/opds/authors", "Bücher gruppiert nach Autoren"},
		{"series", "Nach Serie", "/opds/series", "Buchreihen und Serien"},
	}
	for _, n := range nav {
		fmt.Fprintf(w, `<entry><id>%s</id><title>%s</title><content type="text">%s</content><link rel="subsection" href="%s" type="application/atom+xml;profile=opds-catalog;kind=acquisition"/></entry>`,
			escXML("urn:regal:nav:"+n.id), escXML(n.title), escXML(n.desc), escXML(n.href))
	}
	fmt.Fprint(w, `</feed>`)
}

func handleOPDSBooks(w http.ResponseWriter, r *http.Request) {
	mode := r.PathValue("mode")
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	mu.RLock()
	var list []*Book
	for _, b := range booksList {
		if b.Audio {
			continue
		}
		if mode == "search" && q != "" {
			hay := strings.ToLower(b.Title + " " + b.Author + " " + b.Series)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		list = append(list, b)
	}
	mu.RUnlock()

	title := "Alle Bücher"
	switch mode {
	case "recent":
		title = "Neu hinzugefügt"
		sort.Slice(list, func(i, j int) bool { return list[i].Added > list[j].Added })
		if len(list) > 50 {
			list = list[:50]
		}
	case "search":
		title = "Suche: " + q
	default:
		sort.Slice(list, func(i, j int) bool { return naturalKey(list[i].Title) < naturalKey(list[j].Title) })
	}
	writeOPDSHeader(w, "urn:regal:"+mode, title)
	writeOPDSBookEntries(w, list)
	fmt.Fprint(w, `</feed>`)
}

func handleOPDSGroups(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	mu.RLock()
	counts := map[string]int{}
	for _, b := range booksList {
		if b.Audio {
			continue
		}
		k := b.Author
		if kind == "series" {
			k = b.Series
			if k == "" {
				continue
			}
		} else if k == "" {
			k = "Unbekannt"
		}
		counts[k]++
	}
	mu.RUnlock()

	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return naturalKey(keys[i]) < naturalKey(keys[j]) })

	title := "Autoren"
	if kind == "series" {
		title = "Serien"
	}
	writeOPDSHeader(w, "urn:regal:"+kind, title)
	for _, k := range keys {
		esc := url.PathEscape(k)
		fmt.Fprintf(w, `<entry><id>%s</id><title>%s</title><content type="text">%d Bücher</content><link rel="subsection" href="%s" type="application/atom+xml;profile=opds-catalog;kind=acquisition"/></entry>`,
			escXML("urn:regal:"+kind+":"+esc), escXML(k), counts[k], escXML("/opds/group/"+kind+"/"+esc))
	}
	fmt.Fprint(w, `</feed>`)
}

func handleOPDSGroupItems(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	name, _ := url.PathUnescape(r.PathValue("name"))
	mu.RLock()
	var list []*Book
	for _, b := range booksList {
		if b.Audio {
			continue
		}
		if kind == "series" {
			if b.Series == name {
				list = append(list, b)
			}
		} else {
			a := b.Author
			if a == "" {
				a = "Unbekannt"
			}
			if a == name {
				list = append(list, b)
			}
		}
	}
	mu.RUnlock()
	sort.Slice(list, func(i, j int) bool {
		if kind == "series" && list[i].SeriesIndex != list[j].SeriesIndex {
			return naturalKey(list[i].SeriesIndex) < naturalKey(list[j].SeriesIndex)
		}
		return naturalKey(list[i].Title) < naturalKey(list[j].Title)
	})
	writeOPDSHeader(w, "urn:regal:"+kind+":"+name, name)
	writeOPDSBookEntries(w, list)
	fmt.Fprint(w, `</feed>`)
}

func handleOPDSOpenSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/opensearchdescription+xml; charset=utf-8")
	fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?>
<OpenSearchDescription xmlns="http://a9.com/-/spec/opensearch/1.1/">
<ShortName>Regal</ShortName>
<Description>Regal Bibliothek durchsuchen</Description>
<Url type="application/atom+xml;profile=opds-catalog;kind=acquisition" template="/opds/search?q={searchTerms}"/>
</OpenSearchDescription>`)
}
