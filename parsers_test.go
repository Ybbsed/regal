package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestCleanAndImageSniff(t *testing.T) {
	if got := cleanHTML("<p>Hallo&nbsp;<b>Welt</b>!</p>"); got != "Hallo Welt !" {
		t.Fatalf("cleanHTML = %q", got)
	}
	if got := cleanFileName(`..\evil/path:name?.epub`); got != "path_name_.epub" {
		t.Fatalf("cleanFileName = %q", got)
	}
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	_ = png.Encode(&buf, img)
	if !validImage(buf.Bytes()) || validImage([]byte("<svg></svg>")) {
		t.Fatalf("validImage failed")
	}
}

func TestParseEPUBAndID3v2(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample.epub")
	f, _ := os.Create(p)
	zw := zip.NewWriter(f)
	add := func(name, body string) { w, _ := zw.Create(name); _, _ = w.Write([]byte(body)) }
	add("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	add("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Der Hobbit</dc:title><dc:creator>J.R.R. Tolkien</dc:creator><meta name="calibre:series" content="Mittelerde"/><meta name="calibre:series_index" content="1"/><meta name="cover" content="cov"/></metadata><manifest><item id="cov" href="cover.jpg" media-type="image/jpeg"/></manifest></package>`)
	add("OEBPS/cover.jpg", "\xff\xd8\xff\xd9")
	_ = zw.Close()
	_ = f.Close()

	title, author, series, idx, _, cov := parseEPUB(p)
	if title != "Der Hobbit" || author != "J.R.R. Tolkien" || series != "Mittelerde" || idx != "1" || cov != "OEBPS/cover.jpg" {
		t.Fatalf("parseEPUB mismatch: %q %q %q %q %q", title, author, series, idx, cov)
	}

	frame := func(id string, payload []byte) []byte {
		var out bytes.Buffer
		out.WriteString(id)
		_ = binary.Write(&out, binary.BigEndian, uint32(len(payload)))
		out.Write([]byte{0, 0})
		out.Write(payload)
		return out.Bytes()
	}
	var body bytes.Buffer
	body.Write(frame("TIT2", append([]byte{3}, []byte("Kapitel 1")...)))
	body.Write(frame("TALB", append([]byte{3}, []byte("Der Schwarm")...)))
	body.Write(frame("TPE1", append([]byte{3}, []byte("Frank Schätzing")...)))
	sz := body.Len()
	hdr := []byte{'I', 'D', '3', 3, 0, 0, byte((sz >> 21) & 0x7f), byte((sz >> 14) & 0x7f), byte((sz >> 7) & 0x7f), byte(sz & 0x7f)}
	mp3 := filepath.Join(t.TempDir(), "track.mp3")
	_ = os.WriteFile(mp3, append(hdr, body.Bytes()...), 0644)

	t2, alb, aut, _, _, _ := parseID3v2(mp3, false)
	if t2 != "Kapitel 1" || alb != "Der Schwarm" || aut != "Frank Schätzing" {
		t.Fatalf("parseID3v2 mismatch: %q %q %q", t2, alb, aut)
	}
}
