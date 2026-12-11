package imagex

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func solidImage(width, height int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestResizeModes(t *testing.T) {
	src := solidImage(100, 50, color.RGBA{R: 255, A: 255})
	contain, err := Resize(src, 50, 50, FitContain)
	if err != nil {
		t.Fatal(err)
	}
	if contain.Bounds().Dx() != 50 || contain.Bounds().Dy() != 50 {
		t.Fatalf("contain bounds = %v", contain.Bounds())
	}
	// 上下各留 12.5 像素透明区域，中心为红色。
	r, g, b, a := contain.At(25, 25).RGBA()
	if r>>8 != 255 || g>>8 != 0 || b>>8 != 0 || a>>8 != 255 {
		t.Fatalf("contain center = %d,%d,%d,%d", r>>8, g>>8, b>>8, a>>8)
	}
	if _, _, _, a := contain.At(25, 1).RGBA(); a != 0 {
		t.Fatalf("contain top alpha = %d", a)
	}

	cover, err := Resize(src, 50, 50, FitCover)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := cover.At(0, 0).RGBA(); a>>8 != 255 {
		t.Fatalf("cover corner alpha = %d", a)
	}
	exact, err := Resize(src, 20, 10, FitExact)
	if err != nil {
		t.Fatal(err)
	}
	if exact.Bounds().Dx() != 20 || exact.Bounds().Dy() != 10 {
		t.Fatalf("exact bounds = %v", exact.Bounds())
	}
	if r, _, _, _ := exact.At(10, 5).RGBA(); r>>8 != 255 {
		t.Fatalf("exact color = %d", r>>8)
	}
}

func TestThumbnail(t *testing.T) {
	src := solidImage(100, 50, color.RGBA{G: 255, A: 255})
	thumb, err := Thumbnail(src, 25)
	if err != nil {
		t.Fatal(err)
	}
	if thumb.Bounds().Dx() != 25 || thumb.Bounds().Dy() != 13 {
		t.Fatalf("thumb bounds = %v", thumb.Bounds())
	}
	same, err := Thumbnail(src, 100)
	if err != nil {
		t.Fatal(err)
	}
	if same != src {
		t.Fatal("small image should be returned as-is")
	}
}

func TestCrop(t *testing.T) {
	src := solidImage(50, 50, color.RGBA{B: 255, A: 255})
	cropped, err := Crop(src, image.Rect(10, 10, 30, 20))
	if err != nil {
		t.Fatal(err)
	}
	if cropped.Bounds().Dx() != 20 || cropped.Bounds().Dy() != 10 {
		t.Fatalf("crop bounds = %v", cropped.Bounds())
	}
	if _, _, b, _ := cropped.At(5, 5).RGBA(); b>>8 != 255 {
		t.Fatalf("crop color = %d", b>>8)
	}
}

func TestEncodeDecodeFormats(t *testing.T) {
	src := solidImage(16, 8, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	for _, format := range []string{"jpeg", "jpg", "png", "gif"} {
		data, err := EncodeBytes(src, EncodeOptions{Format: format, Quality: 90})
		if err != nil {
			t.Fatalf("%s encode: %v", format, err)
		}
		if len(data) == 0 {
			t.Fatalf("%s empty", format)
		}
		img, decodedFormat, err := Decode(bytes.NewReader(data), DefaultLimits())
		if err != nil {
			t.Fatalf("%s decode: %v", format, err)
		}
		if img.Bounds().Dx() != 16 || img.Bounds().Dy() != 8 {
			t.Fatalf("%s bounds = %v", format, img.Bounds())
		}
		if decodedFormat == "" {
			t.Fatalf("%s format empty", format)
		}
	}
}

func TestDecodeLimits(t *testing.T) {
	data, err := EncodeBytes(solidImage(100, 100, color.RGBA{A: 255}), EncodeOptions{Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Decode(bytes.NewReader(data), Limits{MaxPixels: 100}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("pixel limit = %v", err)
	}
	if _, _, err := Decode(bytes.NewReader(data), Limits{MaxWidth: 50}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("width limit = %v", err)
	}
	if _, format, err := Decode(bytes.NewReader(data), DefaultLimits()); err != nil || format != "png" {
		t.Fatalf("decode = %q, %v", format, err)
	}
	if _, _, err := Decode(bytes.NewReader([]byte("not an image")), DefaultLimits()); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("invalid data = %v", err)
	}
	if _, _, err := Decode(nil, DefaultLimits()); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("nil reader = %v", err)
	}
}

func TestDecodeFile(t *testing.T) {
	data, _ := EncodeBytes(solidImage(4, 4, color.RGBA{A: 255}), EncodeOptions{Format: "png"})
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := DecodeFile(path, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := DecodeFile(path+".missing", DefaultLimits()); err == nil {
		t.Fatal("missing file should fail")
	}
}

func TestValidation(t *testing.T) {
	src := solidImage(10, 10, color.RGBA{A: 255})
	for _, size := range [][2]int{{0, 10}, {10, 0}, {-1, 10}, {20001, 1}} {
		if _, err := Resize(src, size[0], size[1], FitExact); !errors.Is(err, ErrInvalidSize) {
			t.Fatalf("size %v error = %v", size, err)
		}
	}
	if _, err := Resize(nil, 10, 10, FitExact); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("nil image = %v", err)
	}
	if _, err := Resize(src, 20000, 20000, FitExact); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("huge target = %v", err)
	}
	if _, err := Resize(src, 10, 10, FitMode(99)); !errors.Is(err, ErrInvalidSize) {
		t.Fatalf("bad mode = %v", err)
	}
	if _, err := Crop(src, image.Rect(5, 5, 20, 20)); !errors.Is(err, ErrInvalidSize) {
		t.Fatalf("bad crop = %v", err)
	}
	if _, err := Thumbnail(src, 0); !errors.Is(err, ErrInvalidSize) {
		t.Fatalf("bad thumbnail = %v", err)
	}
	if err := Encode(&bytes.Buffer{}, src, EncodeOptions{Format: "webp"}); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("bad format = %v", err)
	}
	if err := Encode(nil, src, EncodeOptions{Format: "png"}); !errors.Is(err, ErrInvalidImage) {
		t.Fatalf("nil writer = %v", err)
	}
}
