package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// ---------------- EPUB Parser ----------------

func readZipFile(z *zip.ReadCloser, name string, limit int64) []byte {
	f, err := z.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, limit))
	return b
}

func parseEPUB(filePath string) (title, author, series, seriesIdx, desc, coverInside string) {
	z, err := zip.OpenReader(filePath)
	if err != nil {
		return
	}
	defer z.Close()

	var container struct {
		Root []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(readZipFile(z, "META-INF/container.xml", 1<<20), &container); err != nil || len(container.Root) == 0 {
		return
	}
	opfPath := container.Root[0].Path
	opfData := readZipFile(z, opfPath, 5<<20)

	var pkg struct {
		Title       []string `xml:"metadata>title"`
		Creator     []string `xml:"metadata>creator"`
		Description []string `xml:"metadata>description"`
		Meta        []struct {
			Name     string `xml:"name,attr"`
			Content  string `xml:"content,attr"`
			Property string `xml:"property,attr"`
			Value    string `xml:",chardata"`
		} `xml:"metadata>meta"`
		Items []struct {
			ID        string `xml:"id,attr"`
			Href      string `xml:"href,attr"`
			MediaType string `xml:"media-type,attr"`
			Props     string `xml:"properties,attr"`
		} `xml:"manifest>item"`
	}
	if err := xml.Unmarshal(opfData, &pkg); err != nil {
		return
	}
	if len(pkg.Title) > 0 {
		title = strings.TrimSpace(pkg.Title[0])
	}
	if len(pkg.Creator) > 0 {
		author = strings.TrimSpace(pkg.Creator[0])
	}
	if len(pkg.Description) > 0 {
		desc = cleanHTML(pkg.Description[0])
	}

	coverID := ""
	for _, m := range pkg.Meta {
		switch m.Name {
		case "cover":
			coverID = m.Content
		case "calibre:series":
			if series == "" {
				series = strings.TrimSpace(m.Content)
			}
		case "calibre:series_index":
			if seriesIdx == "" {
				seriesIdx = strings.TrimSpace(m.Content)
			}
		}
		switch m.Property {
		case "belongs-to-collection":
			if series == "" {
				series = strings.TrimSpace(m.Value)
			}
		case "group-position":
			if seriesIdx == "" {
				seriesIdx = strings.TrimSpace(m.Value)
			}
		}
	}

	opfDir := path.Dir(opfPath)
	if opfDir == "." {
		opfDir = ""
	}
	fallbackCover := ""
	for _, item := range pkg.Items {
		if item.ID == coverID || strings.Contains(item.Props, "cover-image") {
			if h, err := url.PathUnescape(item.Href); err == nil {
				coverInside = path.Join(opfDir, h)
				break
			}
		}
		if fallbackCover == "" && strings.HasPrefix(item.MediaType, "image/") &&
			(strings.Contains(strings.ToLower(item.ID), "cover") || strings.Contains(strings.ToLower(item.Href), "cover")) {
			if h, err := url.PathUnescape(item.Href); err == nil {
				fallbackCover = path.Join(opfDir, h)
			}
		}
	}
	if coverInside == "" {
		coverInside = fallbackCover
	}
	return
}

// ---------------- MP3 ID3v2 Parser (Pure Go) ----------------

func decodeSynchsafe(b []byte) int {
	return int(b[0]&0x7f)<<21 | int(b[1]&0x7f)<<14 | int(b[2]&0x7f)<<7 | int(b[3]&0x7f)
}

func decodeID3Text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	enc := b[0]
	raw := b[1:]
	switch enc {
	case 0: // ISO-8859-1
		r := make([]rune, len(raw))
		for i, c := range raw {
			r[i] = rune(c)
		}
		return strings.TrimSpace(strings.Trim(string(r), "\x00"))
	case 1, 2: // UTF-16
		le := false
		if enc == 1 && len(raw) >= 2 {
			if raw[0] == 0xFF && raw[1] == 0xFE {
				le = true
				raw = raw[2:]
			} else if raw[0] == 0xFE && raw[1] == 0xFF {
				raw = raw[2:]
			}
		}
		u16 := make([]uint16, 0, len(raw)/2)
		for i := 0; i+1 < len(raw); i += 2 {
			var v uint16
			if le {
				v = binary.LittleEndian.Uint16(raw[i : i+2])
			} else {
				v = binary.BigEndian.Uint16(raw[i : i+2])
			}
			if v == 0 {
				break
			}
			u16 = append(u16, v)
		}
		return strings.TrimSpace(string(utf16.Decode(u16)))
	default: // UTF-8
		return strings.TrimSpace(strings.Trim(string(raw), "\x00"))
	}
}

func parseID3v2(filePath string, wantCover bool) (title, album, author, desc string, hasCover bool, coverBytes []byte) {
	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer f.Close()

	hdr := make([]byte, 10)
	if _, err := io.ReadFull(f, hdr); err != nil || string(hdr[:3]) != "ID3" {
		return
	}
	ver := hdr[3]
	if ver != 3 && ver != 4 {
		return
	}
	tagSize := decodeSynchsafe(hdr[6:10])
	maxRead := 16 << 20
	if !wantCover && tagSize > 8<<20 {
		tagSize = 8 << 20
	}
	if tagSize > maxRead || tagSize <= 0 {
		return
	}

	tag := make([]byte, tagSize)
	n, _ := io.ReadFull(f, tag)
	tag = tag[:n]

	pos := 0
	if hdr[5]&0x40 != 0 && len(tag) >= 4 {
		extSize := int(binary.BigEndian.Uint32(tag[:4]))
		if ver == 4 {
			extSize = decodeSynchsafe(tag[:4])
		}
		if extSize > 0 && extSize < len(tag) {
			pos += extSize
		}
	}

	for pos+10 <= len(tag) {
		if tag[pos] == 0 {
			break
		}
		id := string(tag[pos : pos+4])
		var fsize int
		if ver == 4 {
			fsize = decodeSynchsafe(tag[pos+4 : pos+8])
		} else {
			fsize = int(binary.BigEndian.Uint32(tag[pos+4 : pos+8]))
		}
		pos += 10
		if fsize <= 0 || pos+fsize > len(tag) {
			break
		}
		frame := tag[pos : pos+fsize]
		pos += fsize

		switch id {
		case "TIT2":
			if title == "" {
				title = decodeID3Text(frame)
			}
		case "TALB":
			if album == "" {
				album = decodeID3Text(frame)
			}
		case "TPE1", "TPE2":
			if author == "" {
				author = decodeID3Text(frame)
			}
		case "COMM":
			if desc == "" && len(frame) > 4 {
				enc := frame[0]
				rest := frame[4:]
				if enc == 1 || enc == 2 {
					for i := 0; i+1 < len(rest); i += 2 {
						if rest[i] == 0 && rest[i+1] == 0 {
							rest = rest[i+2:]
							break
						}
					}
				} else if idx := bytes.IndexByte(rest, 0); idx >= 0 {
					rest = rest[idx+1:]
				}
				desc = decodeID3Text(append([]byte{enc}, rest...))
			}
		case "APIC":
			if len(frame) > 10 {
				hasCover = true
				if wantCover && coverBytes == nil {
					enc := frame[0]
					p := 1
					for p < len(frame) && frame[p] != 0 {
						p++
					}
					p++
					p++
					if p < len(frame) {
						if enc == 1 || enc == 2 {
							for p+1 < len(frame) {
								if frame[p] == 0 && frame[p+1] == 0 {
									p += 2
									break
								}
								p += 2
							}
						} else {
							for p < len(frame) && frame[p] != 0 {
								p++
							}
							p++
						}
						if p < len(frame) {
							coverBytes = append([]byte(nil), frame[p:]...)
						}
					}
				}
			}
		}
	}
	return
}

// ---------------- M4B / M4A MP4 Atom Parser (Pure Go) ----------------

type mp4Info struct {
	Title       string
	Author      string
	Album       string
	Description string
	Duration    float64
	Chapters    []Chapter
	HasCover    bool
	Cover       []byte
}

func walkMP4Atoms(r io.ReaderAt, start, end int64, info *mp4Info, wantCover bool, depth int) {
	if depth > 8 {
		return
	}
	off := start
	var hdr [16]byte
	for off+8 <= end {
		if _, err := r.ReadAt(hdr[:8], off); err != nil {
			break
		}
		size := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		hdrLen := int64(8)
		if size == 1 {
			if off+16 > end {
				break
			}
			if _, err := r.ReadAt(hdr[8:16], off+8); err != nil {
				break
			}
			size = int64(binary.BigEndian.Uint64(hdr[8:16]))
			hdrLen = 16
		} else if size == 0 {
			size = end - off
		}
		if size < hdrLen || off+size > end {
			break
		}
		bodyStart := off + hdrLen
		bodyEnd := off + size
		bodySize := bodyEnd - bodyStart

		switch typ {
		case "moov", "udta", "ilst":
			walkMP4Atoms(r, bodyStart, bodyEnd, info, wantCover, depth+1)
		case "meta":
			if bodySize > 4 {
				walkMP4Atoms(r, bodyStart+4, bodyEnd, info, wantCover, depth+1)
			}
		case "mvhd":
			if bodySize >= 20 && bodySize <= 256 {
				buf := make([]byte, bodySize)
				if _, err := r.ReadAt(buf, bodyStart); err == nil {
					if buf[0] == 0 && len(buf) >= 20 {
						ts := binary.BigEndian.Uint32(buf[12:16])
						dur := binary.BigEndian.Uint32(buf[16:20])
						if ts > 0 {
							info.Duration = float64(dur) / float64(ts)
						}
					} else if buf[0] == 1 && len(buf) >= 32 {
						ts := binary.BigEndian.Uint32(buf[20:24])
						dur := binary.BigEndian.Uint64(buf[24:32])
						if ts > 0 {
							info.Duration = float64(dur) / float64(ts)
						}
					}
				}
			}
		case "chpl":
			if bodySize >= 9 && bodySize <= 2<<20 {
				buf := make([]byte, bodySize)
				if _, err := r.ReadAt(buf, bodyStart); err == nil {
					ver := buf[0]
					p := 4
					var count int
					if ver == 1 && p+5 <= len(buf) {
						p += 4
						count = int(buf[p])
						p++
					} else if p+4 <= len(buf) {
						count = int(binary.BigEndian.Uint32(buf[p : p+4]))
						p += 4
					}
					for i := 0; i < count && p+9 <= len(buf); i++ {
						start100ns := binary.BigEndian.Uint64(buf[p : p+8])
						p += 8
						tlen := int(buf[p])
						p++
						if p+tlen > len(buf) {
							break
						}
						chTitle := strings.TrimSpace(string(buf[p : p+tlen]))
						p += tlen
						if chTitle == "" {
							chTitle = fmt.Sprintf("Kapitel %d", i+1)
						}
						info.Chapters = append(info.Chapters, Chapter{
							Title: chTitle,
							Start: float64(start100ns) / 1e7,
						})
					}
				}
			}
		case "\xa9nam", "\xa9ART", "aART", "\xa9alb", "desc", "ldes", "\xa9cmt", "covr":
			if typ == "covr" {
				info.HasCover = true
				if !wantCover {
					break
				}
			}
			if bodySize > 16 && bodySize <= 16<<20 {
				buf := make([]byte, bodySize)
				if _, err := r.ReadAt(buf, bodyStart); err == nil {
					p := 0
					for p+16 <= len(buf) {
						ds := int(binary.BigEndian.Uint32(buf[p : p+4]))
						dt := string(buf[p+4 : p+8])
						if ds < 16 || p+ds > len(buf) {
							break
						}
						if dt == "data" {
							val := buf[p+16 : p+ds]
							switch typ {
							case "\xa9nam":
								info.Title = strings.TrimSpace(string(val))
							case "\xa9ART", "aART":
								if info.Author == "" {
									info.Author = strings.TrimSpace(string(val))
								}
							case "\xa9alb":
								info.Album = strings.TrimSpace(string(val))
							case "desc", "ldes", "\xa9cmt":
								if len(val) > len(info.Description) {
									info.Description = cleanHTML(string(val))
								}
							case "covr":
								if info.Cover == nil {
									info.Cover = append([]byte(nil), val...)
								}
							}
							break
						}
						p += ds
					}
				}
			}
		}
		off += size
	}
}

func parseMP4(filePath string, wantCover bool) mp4Info {
	var info mp4Info
	f, err := os.Open(filePath)
	if err != nil {
		return info
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return info
	}
	walkMP4Atoms(f, 0, st.Size(), &info, wantCover, 0)
	if !wantCover {
		if len(info.Chapters) == 0 {
			info.Chapters = qtChapters(f, st.Size())
		}
	}
	return info
}

// ---------------- QuickTime-Kapitelspur (Audible / Libation) ----------------

type mp4Box struct {
	typ        string
	start, end int64 // Inhalt ohne Header
}

func mp4Children(r io.ReaderAt, parent mp4Box) []mp4Box {
	var out []mp4Box
	var hdr [16]byte
	for off := parent.start; off+8 <= parent.end; {
		if _, err := r.ReadAt(hdr[:8], off); err != nil {
			break
		}
		size, hdrLen := int64(binary.BigEndian.Uint32(hdr[:4])), int64(8)
		if size == 1 {
			if _, err := r.ReadAt(hdr[8:16], off+8); err != nil {
				break
			}
			size, hdrLen = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		} else if size == 0 {
			size = parent.end - off
		}
		if size < hdrLen || size > parent.end-off {
			break
		}
		out = append(out, mp4Box{string(hdr[4:8]), off + hdrLen, off + size})
		off += size
	}
	return out
}

func mp4Find(r io.ReaderAt, b mp4Box, path ...string) (mp4Box, bool) {
next:
	for _, name := range path {
		for _, c := range mp4Children(r, b) {
			if c.typ == name {
				b = c
				continue next
			}
		}
		return mp4Box{}, false
	}
	return b, true
}

// mp4Data liest den Inhalt einer Box; bei Fehlern oder Übergröße nil.
func mp4Data(r io.ReaderAt, parent mp4Box, path ...string) []byte {
	b, ok := mp4Find(r, parent, path...)
	if !ok || b.end-b.start > 16<<20 {
		return nil
	}
	buf := make([]byte, b.end-b.start)
	if _, err := r.ReadAt(buf, b.start); err != nil {
		return nil
	}
	return buf
}

// u32 liest eine Zahl an Position p, außerhalb des Puffers 0.
func u32(b []byte, p int) uint32 {
	if p < 0 || p+4 > len(b) {
		return 0
	}
	return binary.BigEndian.Uint32(b[p:])
}

// versionedField: Feld hinter den Zeitstempeln in tkhd/mdhd.
func versionedField(b []byte) uint32 {
	if len(b) > 0 && b[0] == 1 {
		return u32(b, 20)
	}
	return u32(b, 12)
}

func qtChapters(r io.ReaderAt, size int64) []Chapter {
	moov, ok := mp4Find(r, mp4Box{end: size}, "moov")
	if !ok {
		return nil
	}
	tracks := map[uint32]mp4Box{}
	var refs []uint32 // als Kapitelspur referenzierte Tracks
	for _, t := range mp4Children(r, moov) {
		if t.typ != "trak" {
			continue
		}
		tracks[versionedField(mp4Data(r, t, "tkhd"))] = t
		chap := mp4Data(r, t, "tref", "chap")
		for p := 0; p+4 <= len(chap); p += 4 {
			refs = append(refs, u32(chap, p))
		}
	}
	for _, id := range refs {
		t, ok := tracks[id]
		if !ok {
			continue
		}
		hdlr := mp4Data(r, t, "mdia", "hdlr")
		if len(hdlr) < 12 || (string(hdlr[8:12]) != "text" && string(hdlr[8:12]) != "sbtl") {
			continue // z. B. Kapitelbilder
		}
		if ch := textTrackChapters(r, t); len(ch) > 0 {
			return ch
		}
	}
	return nil
}

func textTrackChapters(r io.ReaderAt, trak mp4Box) []Chapter {
	scale := versionedField(mp4Data(r, trak, "mdia", "mdhd"))
	stbl, ok := mp4Find(r, trak, "mdia", "minf", "stbl")
	if !ok || scale == 0 {
		return nil
	}
	stts := mp4Data(r, stbl, "stts") // Dauer je Sample
	stsz := mp4Data(r, stbl, "stsz") // Größe je Sample
	stsc := mp4Data(r, stbl, "stsc") // Samples je Block
	offs, width := mp4Data(r, stbl, "stco"), 4
	if offs == nil {
		offs, width = mp4Data(r, stbl, "co64"), 8
	}
	count := int(u32(stsz, 8))
	if count <= 0 || count > 10000 {
		return nil
	}

	var starts []float64
	var t uint64
	for p := 8; p+8 <= len(stts) && len(starts) < count; p += 8 {
		for n := u32(stts, p); n > 0 && len(starts) < count; n-- {
			starts = append(starts, float64(t)/float64(scale))
			t += uint64(u32(stts, p+4))
		}
	}

	var out []Chapter
	sample, entry := 0, 8
	chunks := int(u32(offs, 4))
	for chunk := 0; chunk < chunks && sample < count; chunk++ {
		pos := 8 + chunk*width
		if pos+width > len(offs) {
			break
		}
		var off int64
		if width == 8 {
			off = int64(binary.BigEndian.Uint64(offs[pos:]))
		} else {
			off = int64(u32(offs, pos))
		}
		for entry+12 < len(stsc) && int(u32(stsc, entry+12)) <= chunk+1 {
			entry += 12
		}
		for n := u32(stsc, entry+4); n > 0 && sample < count && sample < len(starts); n-- {
			length := int(u32(stsz, 4))
			if length == 0 {
				length = int(u32(stsz, 12+4*sample))
			}
			title := ""
			if length >= 2 && length <= 4096 {
				buf := make([]byte, length)
				if _, err := r.ReadAt(buf, off); err == nil {
					title = chapterText(buf)
				}
			}
			if title == "" {
				title = fmt.Sprintf("Kapitel %d", sample+1)
			}
			out = append(out, Chapter{Title: title, Start: starts[sample]})
			off += int64(length)
			sample++
		}
	}
	return out
}

// chapterText: 2 Byte Länge, dann UTF-8 oder UTF-16 mit BOM.
func chapterText(b []byte) string {
	n := int(binary.BigEndian.Uint16(b))
	if n > len(b)-2 {
		n = len(b) - 2
	}
	b = b[2 : 2+n]
	if len(b) >= 2 && (b[0] == 0xFE && b[1] == 0xFF || b[0] == 0xFF && b[1] == 0xFE) {
		var order binary.ByteOrder = binary.BigEndian
		if b[0] == 0xFF {
			order = binary.LittleEndian
		}
		var u []uint16
		for p := 2; p+2 <= len(b); p += 2 {
			u = append(u, order.Uint16(b[p:]))
		}
		return strings.TrimSpace(string(utf16.Decode(u)))
	}
	return strings.TrimSpace(string(b))
}

// ---------------- Library Scanner ----------------

// readMetadata liest die Tags einer einzelnen Datei.
func readMetadata(p string) (ce CacheEntry) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("  Fehler in Datei %s: %v\n", p, r)
		}
	}()
	ext := strings.ToLower(filepath.Ext(p))
	switch ext {
	case ".epub":
		t, a, s, si, d, cv := parseEPUB(p)
		ce.Title = t
		ce.Author = a
		ce.Series = s
		ce.SeriesIndex = si
		ce.Description = d
		if cv != "" {
			ce.CoverKind = "epub"
			ce.CoverRef = cv
		}
	case ".m4b", ".m4a":
		mi := parseMP4(p, false)
		ce.Title = mi.Title
		ce.Album = strings.TrimSpace(mi.Album)
		ce.Author = mi.Author
		ce.Description = mi.Description
		ce.Duration = mi.Duration
		ce.Chapters = mi.Chapters
		if mi.HasCover {
			ce.CoverKind = "m4b"
			ce.CoverRef = p
		}
	case ".mp3":
		t, alb, a, d, hasCv, _ := parseID3v2(p, false)
		ce.Title = t
		ce.Album = strings.TrimSpace(alb)
		ce.Author = a
		ce.Description = d
		ce.Duration = parseMP3Duration(p)
		if hasCv {
			ce.CoverKind = "mp3"
			ce.CoverRef = p
		}
	}
	if !strings.HasPrefix(mimeTypes[ext], "audio") {
		ce.PartialMD5 = computeKOReaderPartialMD5(p)
		ce.FilenameMD5 = md5Hex([]byte(filepath.Base(p)))
	}
	return ce
}

// ---------------- MP3 Dauer-Parser (Xing / Info / VBRI / CBR) ----------------

type mp3FrameHdr struct {
	version    byte // 0=MPEG2.5, 2=MPEG2, 3=MPEG1
	layer      byte // 1=Layer III, 2=Layer II, 3=Layer I
	bitrate    int  // bits/s
	sampleRate int  // Hz
	samples    int  // Samples pro Frame
	frameLen   int  // Bytes pro Frame
	mono       bool
	crc        bool
}

var (
	mp3BitratesM1L1  = [16]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
	mp3BitratesM1L2  = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
	mp3BitratesM1L3  = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3BitratesM2L1  = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}
	mp3BitratesM2L23 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mp3SampleRates   = [4][3]int{
		0: {11025, 12000, 8000},  // MPEG 2.5
		2: {22050, 24000, 16000}, // MPEG 2
		3: {44100, 48000, 32000}, // MPEG 1
	}
)

func parseMP3FrameHeader(b []byte) (mp3FrameHdr, bool) {
	if len(b) < 4 || b[0] != 0xFF || (b[1]&0xE0) != 0xE0 {
		return mp3FrameHdr{}, false
	}
	ver := (b[1] >> 3) & 0x03
	layer := (b[1] >> 1) & 0x03
	brIdx := (b[2] >> 4) & 0x0F
	srIdx := (b[2] >> 2) & 0x03
	pad := int((b[2] >> 1) & 0x01)
	if ver == 1 || layer == 0 || brIdx == 0 || brIdx == 15 || srIdx == 3 {
		return mp3FrameHdr{}, false
	}
	var kbps int
	switch {
	case ver == 3 && layer == 3:
		kbps = mp3BitratesM1L1[brIdx]
	case ver == 3 && layer == 2:
		kbps = mp3BitratesM1L2[brIdx]
	case ver == 3 && layer == 1:
		kbps = mp3BitratesM1L3[brIdx]
	case layer == 3:
		kbps = mp3BitratesM2L1[brIdx]
	default:
		kbps = mp3BitratesM2L23[brIdx]
	}
	sr := mp3SampleRates[ver][srIdx]
	if kbps == 0 || sr == 0 {
		return mp3FrameHdr{}, false
	}
	br := kbps * 1000
	samples := 1152
	if layer == 3 {
		samples = 384
	} else if layer == 1 && ver != 3 {
		samples = 576
	}
	var flen int
	if layer == 3 {
		flen = (12*br/sr + pad) * 4
	} else {
		flen = (samples/8)*br/sr + pad
	}
	if flen < 24 {
		return mp3FrameHdr{}, false
	}
	return mp3FrameHdr{
		version:    ver,
		layer:      layer,
		bitrate:    br,
		sampleRate: sr,
		samples:    samples,
		frameLen:   flen,
		mono:       ((b[3] >> 6) & 0x03) == 3,
		crc:        (b[1] & 0x01) == 0,
	}, true
}

// parseMP3Duration ermittelt die Abspieldauer einer MP3-Datei in Sekunden (Pure Go).
// Nutzt Xing-/Info-/VBRI-Header bei VBR-Dateien und prüft sonst zwei aufeinanderfolgende
// Frames für eine verlässliche CBR-Berechnung.
func parseMP3Duration(filePath string) float64 {
	f, err := os.Open(filePath)
	if err != nil {
		return 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 64 {
		return 0
	}
	fileSize := st.Size()

	// ID3v2-Header am Dateianfang überspringen (inkl. optionalem 10-Byte-Footer).
	var audioStart int64
	var id3 [10]byte
	if _, err := f.ReadAt(id3[:], 0); err == nil && string(id3[:3]) == "ID3" && id3[3] <= 4 {
		sz := int64(decodeSynchsafe(id3[6:10]))
		if sz > 0 && 10+sz < fileSize {
			audioStart = 10 + sz
			if id3[5]&0x10 != 0 && audioStart+10 < fileSize {
				audioStart += 10
			}
		}
	}

	// ID3v1-Tag am Dateiende abziehen.
	audioEnd := fileSize
	if audioEnd-audioStart > 128 {
		var tail [3]byte
		if _, err := f.ReadAt(tail[:], fileSize-128); err == nil && string(tail[:]) == "TAG" {
			audioEnd -= 128
		}
	}

	// Bis zu 64 KiB ab audioStart nach dem ersten gültigen MPEG-Frame durchsuchen.
	scanLen := int64(64 << 10)
	if rem := audioEnd - audioStart; rem < scanLen {
		scanLen = rem
	}
	if scanLen < 24 {
		return 0
	}
	buf := make([]byte, scanLen)
	n, _ := f.ReadAt(buf, audioStart)
	buf = buf[:n]

	for i := 0; i+4 <= len(buf); i++ {
		if buf[i] != 0xFF || (buf[i+1]&0xE0) != 0xE0 {
			continue
		}
		hdr, ok := parseMP3FrameHeader(buf[i:])
		if !ok {
			continue
		}

		// 1. Xing / Info VBR-Header im ersten Frame prüfen.
		sideInfo := 32
		if hdr.version == 3 && hdr.mono {
			sideInfo = 17
		} else if hdr.version != 3 && hdr.mono {
			sideInfo = 9
		} else if hdr.version != 3 {
			sideInfo = 17
		}
		xoff := i + 4 + sideInfo
		if hdr.crc {
			xoff += 2
		}
		if xoff+12 <= len(buf) {
			tag := string(buf[xoff : xoff+4])
			if tag == "Xing" || tag == "Info" {
				flags := binary.BigEndian.Uint32(buf[xoff+4 : xoff+8])
				if flags&0x01 != 0 {
					frames := binary.BigEndian.Uint32(buf[xoff+8 : xoff+12])
					if frames > 0 {
						dur := float64(frames) * float64(hdr.samples) / float64(hdr.sampleRate)
						if dur > 0 && dur < 200*3600 {
							return dur
						}
					}
				}
			}
		}

		// 2. Fraunhofer VBRI-Header (fester Offset 36 Bytes ab Frame-Start).
		voff := i + 36
		if voff+18 <= len(buf) && string(buf[voff:voff+4]) == "VBRI" {
			frames := binary.BigEndian.Uint32(buf[voff+14 : voff+18])
			if frames > 0 {
				dur := float64(frames) * float64(hdr.samples) / float64(hdr.sampleRate)
				if dur > 0 && dur < 200*3600 {
					return dur
				}
			}
		}

		// 3. CBR-Fallback: zweites gültiges Frame an frameLen-Abstand verifizieren.
		nextOff := i + hdr.frameLen
		if nextOff+4 <= len(buf) {
			if next, ok := parseMP3FrameHeader(buf[nextOff:]); ok && next.version == hdr.version && next.layer == hdr.layer {
				audioBytes := audioEnd - (audioStart + int64(i))
				if audioBytes > 0 {
					dur := float64(audioBytes) * 8.0 / float64(hdr.bitrate)
					if dur > 0 && dur < 200*3600 {
						return dur
					}
				}
			}
		}
	}
	return 0
}
