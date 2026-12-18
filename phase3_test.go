package main

import (
	"bytes"
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeMP3Frame baut ein gültiges MPEG1 Layer III 128 kbps / 44.1 kHz Stereo-Frame (417 Bytes).
func makeMP3Frame() []byte {
	frame := make([]byte, 417)
	frame[0] = 0xFF
	frame[1] = 0xFB // MPEG1, Layer III, kein CRC
	frame[2] = 0x90 // 128 kbps (idx 9), 44100 Hz (idx 0), padding 0
	frame[3] = 0x00 // Stereo
	return frame
}

func TestParseMP3DurationCBRAndID3v2(t *testing.T) {
	var data bytes.Buffer
	data.Write([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 20})
	data.Write(make([]byte, 20))
	for i := 0; i < 100; i++ {
		data.Write(makeMP3Frame())
	}
	id3v1 := make([]byte, 128)
	copy(id3v1, "TAG")
	data.Write(id3v1)

	p := filepath.Join(t.TempDir(), "cbr.mp3")
	if err := os.WriteFile(p, data.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	got := parseMP3Duration(p)
	want := float64(100*417) * 8.0 / 128000.0
	if math.Abs(got-want) > 0.05 {
		t.Fatalf("CBR parseMP3Duration = %.4f, want %.4f", got, want)
	}
}

func TestParseMP3DurationXingVBR(t *testing.T) {
	frame := makeMP3Frame()
	copy(frame[36:40], "Xing")
	binary.BigEndian.PutUint32(frame[40:44], 0x01)
	binary.BigEndian.PutUint32(frame[44:48], 1000)

	p := filepath.Join(t.TempDir(), "vbr.mp3")
	if err := os.WriteFile(p, frame, 0644); err != nil {
		t.Fatal(err)
	}
	got := parseMP3Duration(p)
	want := 1000.0 * 1152.0 / 44100.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("Xing parseMP3Duration = %.4f, want %.4f", got, want)
	}
}

func TestParseMP3DurationInvalid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "broken.mp3")
	_ = os.WriteFile(p, []byte("not an mp3 file at all"), 0644)
	if got := parseMP3Duration(p); got != 0 {
		t.Fatalf("expected 0 for invalid mp3, got %.4f", got)
	}
}

func TestComputeShelfNamesDisambiguation(t *testing.T) {
	tmp := t.TempDir()
	a := filepath.Join(tmp, "DE", "Audio")
	b := filepath.Join(tmp, "ENG", "Audio")
	c := filepath.Join(tmp, "Podcasts")
	names := computeShelfNames([]string{a, b, c})
	if names[a] != "DE / Audio" || names[b] != "ENG / Audio" || names[c] != "Podcasts" {
		t.Fatalf("unexpected shelf names: %+v", names)
	}
}

func TestBookSpeedOverrideAndFileDurations(t *testing.T) {
	tmp := t.TempDir()
	libDE := filepath.Join(tmp, "DE")
	bookDir := filepath.Join(libDE, "Autor", "MultiMP3")
	_ = os.MkdirAll(bookDir, 0755)

	frame1 := makeMP3Frame()
	copy(frame1[36:40], "Xing")
	binary.BigEndian.PutUint32(frame1[40:44], 1)
	binary.BigEndian.PutUint32(frame1[44:48], 500)

	frame2 := makeMP3Frame()
	copy(frame2[36:40], "Xing")
	binary.BigEndian.PutUint32(frame2[40:44], 1)
	binary.BigEndian.PutUint32(frame2[44:48], 1000)

	_ = os.WriteFile(filepath.Join(bookDir, "01.mp3"), frame1, 0644)
	_ = os.WriteFile(filepath.Join(bookDir, "02.mp3"), frame2, 0644)

	oldRoot, oldData, oldCache, oldCover := rootDir, dataPath, cachePath, coverDir
	defer func() { rootDir, dataPath, cachePath, coverDir = oldRoot, oldData, oldCache, oldCover }()
	rootDir, dataPath, cachePath, coverDir = tmp, filepath.Join(tmp, "regal_data.json"), filepath.Join(tmp, "regal_cache.json"), filepath.Join(tmp, "regal_covers")

	mu.Lock()
	state = AppState{
		Config:    Config{Folders: []string{libDE}, SyncUser: "regal"},
		Pos:       map[string]Pos{},
		Bookmarks: map[string][]Bookmark{},
		Overrides: map[string]MetaOverride{},
		KOSync:    map[string]KOSyncEntry{},
	}
	metaCache = map[string]CacheEntry{}
	mu.Unlock()

	list := rescanLibrary()
	if len(list) != 1 {
		t.Fatalf("expected 1 grouped book, got %d", len(list))
	}
	b := list[0]
	if b.Shelf != "DE" {
		t.Fatalf("expected shelf DE, got %q", b.Shelf)
	}
	if len(b.FileDurations) != 2 || b.Duration <= 0 {
		t.Fatalf("expected 2 fileDurations and total duration > 0, got %+v / %.2f", b.FileDurations, b.Duration)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/meta/"+b.ID, strings.NewReader(`{"speed":1.35}`))
	req.SetPathValue("id", b.ID)
	rr := httptest.NewRecorder()
	handleAPIMeta(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("handleAPIMeta speed status = %d", rr.Code)
	}
	if got := getBook(b.ID).Speed; math.Abs(got-1.35) > 1e-6 {
		t.Fatalf("expected book speed 1.35, got %.2f", got)
	}

	reqReset := httptest.NewRequest(http.MethodPost, "/api/meta/"+b.ID, strings.NewReader(`{"speed":0}`))
	reqReset.SetPathValue("id", b.ID)
	rr2 := httptest.NewRecorder()
	handleAPIMeta(rr2, reqReset)
	if rr2.Code != http.StatusOK || getBook(b.ID).Speed != 0 {
		t.Fatalf("expected speed reset to 0, got code=%d speed=%.2f", rr2.Code, getBook(b.ID).Speed)
	}
}
