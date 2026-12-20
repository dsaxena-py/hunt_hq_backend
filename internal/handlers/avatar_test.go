package handlers

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func pngOf(w, h int, fill color.Color) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, fill)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func TestMakeAvatar(t *testing.T) {
	// A wide, see-through PNG becomes a 256px square JPEG on white.
	out, err := MakeAvatar(pngOf(800, 400, color.NRGBA{}))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal("not a JPEG:", err)
	}
	if b := img.Bounds(); b.Dx() != AvatarSize || b.Dy() != AvatarSize {
		t.Fatalf("size %v", b)
	}
	if r, g, bl, _ := img.At(10, 10).RGBA(); r>>8 < 245 || g>>8 < 245 || bl>>8 < 245 {
		t.Fatalf("transparent pixels should be white, got %d %d %d", r>>8, g>>8, bl>>8)
	}

	// Small images are cropped but not enlarged; colors survive.
	out, err = MakeAvatar(pngOf(50, 80, color.NRGBA{R: 200, G: 40, B: 40, A: 255}))
	if err != nil {
		t.Fatal(err)
	}
	img, _ = jpeg.Decode(bytes.NewReader(out))
	if b := img.Bounds(); b.Dx() != 50 || b.Dy() != 50 {
		t.Fatalf("size %v", b)
	}
	if r, _, _, _ := img.At(25, 25).RGBA(); r>>8 < 180 {
		t.Fatalf("red lost: %d", r>>8)
	}

	// Re-encoding drops metadata: a JPEG with an EXIF block comes back without it.
	var j bytes.Buffer
	_ = jpeg.Encode(&j, image.NewRGBA(image.Rect(0, 0, 40, 40)), nil)
	exif := append([]byte{0xFF, 0xE1, 0x00, 0x10}, []byte("Exif\x00\x00GPS-DATA")...)
	withExif := append(append([]byte{0xFF, 0xD8}, exif...), j.Bytes()[2:]...)
	out, err = MakeAvatar(withExif)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("GPS-DATA")) {
		t.Fatal("metadata kept")
	}

	// Anything but JPEG or PNG is refused.
	var g bytes.Buffer
	_ = gif.Encode(&g, image.NewPaletted(image.Rect(0, 0, 10, 10), []color.Color{color.Black}), nil)
	for name, data := range map[string][]byte{"gif": g.Bytes(), "text": []byte("<svg onload=alert(1)>"), "empty": nil} {
		if _, err := MakeAvatar(data); err != errBadAvatar {
			t.Errorf("%s: got %v", name, err)
		}
	}
}
