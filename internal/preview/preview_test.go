package preview_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/EugeneShtoka/kith/internal/preview"
)

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A picture is scaled to fit the side, its shape kept, never up, as a JPEG; what was
// transparent is white.
func TestAPictureFitsTheSide(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		w, h, side, wantW, wantH int
	}{
		{1000, 500, 320, 320, 160},
		{500, 1000, 320, 160, 320},
		{100, 50, 320, 100, 50},
		{3000, 1, 320, 320, 1},
	} {
		src := image.NewNRGBA(image.Rect(0, 0, tc.w, tc.h)) // transparent throughout
		out, err := preview.Scale(pngOf(t, src), tc.side)
		if err != nil {
			t.Fatalf("%d×%d: %v", tc.w, tc.h, err)
		}
		got, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatalf("%d×%d: not a JPEG: %v", tc.w, tc.h, err)
		}
		if b := got.Bounds(); b.Dx() != tc.wantW || b.Dy() != tc.wantH {
			t.Errorf("%d×%d fit to %d = %d×%d, want %d×%d", tc.w, tc.h, tc.side, b.Dx(), b.Dy(), tc.wantW, tc.wantH)
		}
		if r, g, b, _ := got.At(0, 0).RGBA(); r>>8 < 0xf0 || g>>8 < 0xf0 || b>>8 < 0xf0 {
			t.Errorf("%d×%d: transparent became %v, want white", tc.w, tc.h, color.RGBAModel.Convert(got.At(0, 0)))
		}
	}
}

// pngClaiming is a PNG header saying the picture is w×h, with no pixels after it.
func pngClaiming(w, h uint32) []byte {
	b := []byte("\x89PNG\r\n\x1a\n")
	ihdr := binary.BigEndian.AppendUint32(nil, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 2, 0, 0, 0) // 8-bit RGB
	chunk := append([]byte("IHDR"), ihdr...)
	b = binary.BigEndian.AppendUint32(b, uint32(len(ihdr)))
	b = append(b, chunk...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(chunk))
}

// What is no picture, a picture claiming more pixels than are decoded, or no side, is
// refused as no picture.
func TestWhatIsNoPictureIsRefused(t *testing.T) {
	t.Parallel()
	small := pngOf(t, image.NewNRGBA(image.Rect(0, 0, 4, 4)))
	for name, tc := range map[string]struct {
		data []byte
		side int
	}{
		"text":      {[]byte("not a picture"), 320},
		"empty":     {nil, 320},
		"huge":      {pngClaiming(20000, 20000), 320},
		"cut short": {small[:len(small)/2], 320},
		"no side":   {small, 0},
		"negative":  {small, -1},
	} {
		if _, err := preview.Scale(tc.data, tc.side); !errors.Is(err, preview.ErrNotImage) {
			t.Errorf("%s: err = %v, want ErrNotImage", name, err)
		}
	}
	// Refused on its header, before any pixel is decoded.
	if _, err := preview.Scale(pngClaiming(20000, 20000), 320); err == nil || !strings.Contains(err.Error(), "20000×20000") {
		t.Errorf("a picture claiming 400 megapixels: err = %v, want it refused for its size", err)
	}
}
