package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// exifAPP1 builds an APP1 segment holding a minimal EXIF block: a TIFF
// header and one IFD with a single orientation entry.
func exifAPP1(order binary.ByteOrder, orientation uint16) []byte {
	tiff := make([]byte, 8+2+12+4)
	if order == binary.LittleEndian {
		copy(tiff, "II")
	} else {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8) // IFD0 right after the header
	order.PutUint16(tiff[8:], 1) // one entry
	entry := tiff[10:]
	order.PutUint16(entry[0:], 0x0112) // orientation
	order.PutUint16(entry[2:], 3)      // SHORT
	order.PutUint32(entry[4:], 1)      // count
	order.PutUint16(entry[8:], orientation)
	// next IFD offset: zero, already

	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	return append(seg, payload...)
}

// withEXIF inserts an EXIF segment straight after a JPEG's SOI marker, where
// a camera puts it.
func withEXIF(jpg []byte, app1 []byte) []byte {
	out := append([]byte{}, jpg[:2]...)
	out = append(out, app1...)
	return append(out, jpg[2:]...)
}

func TestReadOrientation(t *testing.T) {
	plain := encodeJPEG(t, drawing(16, 8))

	cases := []struct {
		name string
		raw  []byte
		want Orientation
	}{
		{"no exif", plain, 1},
		{"little-endian 6", withEXIF(plain, exifAPP1(binary.LittleEndian, 6)), 6},
		{"big-endian 8", withEXIF(plain, exifAPP1(binary.BigEndian, 8)), 8},
		{"big-endian 3", withEXIF(plain, exifAPP1(binary.BigEndian, 3)), 3},
		{"out of range value", withEXIF(plain, exifAPP1(binary.LittleEndian, 42)), 1},
		{"truncated", withEXIF(plain, exifAPP1(binary.LittleEndian, 6))[:20], 1},
		{"not an image", []byte("hello world"), 1},
		{"empty", nil, 1},
	}
	for _, tc := range cases {
		if got := ReadOrientation(tc.raw); got != tc.want {
			t.Errorf("%s: orientation = %d, want %d", tc.name, got, tc.want)
		}
	}

	// A TIFF file is the same structure without the JPEG wrapping.
	tiff := exifAPP1(binary.LittleEndian, 5)[4+6:]
	if got := ReadOrientation(tiff); got != 5 {
		t.Errorf("tiff: orientation = %d, want 5", got)
	}
}

// TestOrientCoversEveryValue checks each orientation on a 3x2 image whose
// pixels are all distinct, against where EXIF says each one belongs.
func TestOrientCoversEveryValue(t *testing.T) {
	// Stored:      Displayed for each orientation, as stored-pixel labels:
	//   a b c
	//   d e f
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	labels := "abcdef"
	for i := 0; i < 6; i++ {
		src.Set(i%3, i/3, color.RGBA{R: labels[i], A: 255})
	}

	want := map[Orientation][]string{
		1: {"abc", "def"},
		2: {"cba", "fed"},
		3: {"fed", "cba"},
		4: {"def", "abc"},
		5: {"ad", "be", "cf"},
		6: {"da", "eb", "fc"},
		7: {"fc", "eb", "da"},
		8: {"cf", "be", "ad"},
	}
	for o, rows := range want {
		got := orient(src, o)
		if got.Bounds().Dx() != len(rows[0]) || got.Bounds().Dy() != len(rows) {
			t.Errorf("orientation %d: size %v, want %dx%d", o, got.Bounds().Size(), len(rows[0]), len(rows))
			continue
		}
		for y, row := range rows {
			for x := range row {
				if r := got.RGBAAt(x, y).R; r != row[x] {
					t.Errorf("orientation %d: pixel (%d,%d) = %q, want %q", o, x, y, r, row[x])
				}
			}
		}
	}
}

// TestDeriveAppliesOrientation6 is the case phones produce: a portrait photo
// stored landscape, flagged "turn a quarter clockwise".
func TestDeriveAppliesOrientation6(t *testing.T) {
	// Stored 1200x800, blue, with a red block in the stored top-left corner.
	stored := image.NewRGBA(image.Rect(0, 0, 1200, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 1200; x++ {
			c := color.RGBA{B: 255, A: 255}
			if x < 300 && y < 200 {
				c = color.RGBA{R: 255, A: 255}
			}
			stored.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, stored, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	original := withEXIF(buf.Bytes(), exifAPP1(binary.BigEndian, 6))

	dims, variants, err := Derive(bytes.NewReader(original))
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if dims.Width != 800 || dims.Height != 1200 {
		t.Errorf("dimensions = %dx%d, want the displayed 800x1200", dims.Width, dims.Height)
	}

	thumb, ok := variants["thumb"]
	if !ok {
		t.Fatalf("no thumb; got %d variants", len(variants))
	}
	img, err := jpeg.Decode(bytes.NewReader(thumb))
	if err != nil {
		t.Fatal(err)
	}
	wantW, wantH := Fit(dims, 400)
	if b := img.Bounds(); b.Dx() != wantW || b.Dy() != wantH {
		t.Fatalf("thumb = %dx%d, want %dx%d (portrait)", b.Dx(), b.Dy(), wantW, wantH)
	}

	// A quarter turn clockwise carries the stored top-left corner to the
	// displayed top-right.
	isRed := func(x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		return r > 0xC000 && g < 0x4000 && b < 0x4000
	}
	w := img.Bounds().Dx()
	if !isRed(w-10, 10) {
		t.Error("the displayed top-right is not red; the thumb was not turned clockwise")
	}
	if isRed(10, 10) {
		t.Error("the displayed top-left is red; the thumb is still sideways")
	}
	if isRed(w-10, img.Bounds().Dy()-10) {
		t.Error("the displayed bottom-right is red; the thumb was turned the wrong way")
	}
}

func TestDeriveWithoutOrientationIsUnchanged(t *testing.T) {
	original := withEXIF(encodeJPEG(t, drawing(1200, 800)), exifAPP1(binary.LittleEndian, 1))
	dims, _, err := Derive(bytes.NewReader(original))
	if err != nil {
		t.Fatal(err)
	}
	if dims.Width != 1200 || dims.Height != 800 {
		t.Errorf("dimensions = %dx%d, want 1200x800", dims.Width, dims.Height)
	}
}
