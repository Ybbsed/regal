package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestCleanBookForLookup(t *testing.T) {
	c1 := cleanBookForLookup("07 The Last Battle", "Chronicles of Narnia Books 1-7", "", "")
	if c1.Title != "The Last Battle" || c1.SeriesIndex != "7" || c1.Author != "" || c1.Series != "Chronicles of Narnia" {
		t.Fatalf("unexpected Narnia clean result: %+v", c1)
	}
	c2 := cleanBookForLookup("2016 - End of Watch (read by Will Patton)", "Stephen King", "", "")
	if c2.Title != "End of Watch" || c2.Author != "Stephen King" {
		t.Fatalf("unexpected King clean result: %+v", c2)
	}
	c3 := cleanBookForLookup("Court of Thorns and Roses, A", "Sarah J. Maas", "", "")
	if c3.Title != "A Court of Thorns and Roses" {
		t.Fatalf("unexpected article flip: %+v", c3)
	}
}

func TestExtractSeriesAndAllowedURL(t *testing.T) {
	title, ser, idx := extractSeriesFromResult("The Last Battle (The Chronicles of Narnia, Book 7)")
	if title != "The Last Battle" || ser != "The Chronicles of Narnia" || idx != "7" {
		t.Fatalf("extractSeriesFromResult = (%q, %q, %q)", title, ser, idx)
	}
	if !isAllowedCoverURL("https://is1-ssl.mzstatic.com/image/thumb/Music124/v4/1000x1000bb.jpg") {
		t.Fatalf("expected mzstatic.com to be allowed")
	}
	if !isAllowedCoverURL("https://ia800100.us.archive.org/book_cover.jpg") {
		t.Fatalf("expected archive.org to be allowed")
	}
	if isAllowedCoverURL("http://127.0.0.1:8765/cover/1") || isAllowedCoverURL("https://evil.example/a.jpg") {
		t.Fatalf("expected untrusted URL to be rejected")
	}
}

func TestIsGrayscaleBytes(t *testing.T) {
	var grayBuf, colBuf bytes.Buffer
	gImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	cImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			gImg.Set(x, y, color.RGBA{120, 120, 120, 255})
			cImg.Set(x, y, color.RGBA{220, 60, 30, 255})
		}
	}
	_ = png.Encode(&grayBuf, gImg)
	_ = png.Encode(&colBuf, cImg)
	if !isGrayscaleBytes(grayBuf.Bytes()) || isGrayscaleBytes(colBuf.Bytes()) {
		t.Fatalf("grayscale detection mismatch")
	}
}
