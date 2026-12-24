// Package preview scales a picture down to a small JPEG: what kithd answers a LoadImage
// asking max_side with, for a device to keep while it cannot reach kithd.
package preview

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // a GIF's first frame
	"image/jpeg"
	_ "image/png" // PNG pictures

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // WebP pictures
)

// ErrNotImage is an attachment that is no picture this package reads.
var ErrNotImage = errors.New("preview: not a picture kith reads")

// maxPixels bounds the picture decoded, which a network's sender chose: one claiming
// to be larger would take gigabytes to decode.
const maxPixels = 100 << 20

// Scale is data, a picture, scaled to fit side pixels a side (never up) as a JPEG, on
// white where it was transparent.
func Scale(data []byte, side int) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || side <= 0 {
		return nil, ErrNotImage
	}
	if cfg.Width*cfg.Height > maxPixels {
		return nil, fmt.Errorf("%w: %d×%d pixels", ErrNotImage, cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotImage, err)
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	if longer := max(w, h); longer > side {
		w, h = max(1, w*side/longer), max(1, h*side/longer)
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	// BiLinear widens its kernel as it shrinks, so a photo scaled tenfold does not alias.
	draw.BiLinear.Scale(out, out.Bounds(), src, src.Bounds(), draw.Over, nil)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, fmt.Errorf("preview: %w", err)
	}
	return b.Bytes(), nil
}
