package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	_ "image/gif" // decoders for the black-and-white pictures
	"image/jpeg"
	_ "image/png"
)

// A decoded picture takes far more memory than its file, so on a small server
// one is decoded at a time (Server.decoding), and only if what it needs fits.
const (
	// maxPixels limits how long decoding a picture can take.
	maxPixels = 40_000_000
	// maxDecode is how many bytes decoding a picture may take: room for a 40
	// megapixel photo, or a 12 megapixel progressive one, which takes five
	// times as much for its size.
	maxDecode = 96 << 20
)

// errTooBig means a picture has more pixels than the paper decodes.
var errTooBig = errors.New("picture too big to decode")

// grayPicture is grayJPEG, one at a time. The error is gate.ErrBusy if the
// others take too long.
func (s *Server) grayPicture(ctx context.Context, data []byte, maxWidth int, paper uint8) ([]byte, error) {
	leave, err := s.decoding.Enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return grayJPEG(data, maxWidth, paper)
}

// grayJPEG decodes a picture and returns it in shades of grey, scaled down
// to at most maxWidth wide by averaging (never up), as a JPEG. paper is the
// grey its white becomes (255 keeps white), so a picture without a frame
// can sit on the page's own paper colour.
func grayJPEG(data []byte, maxWidth int, paper uint8) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("empty picture")
	}
	if cfg.Width > maxPixels/cfg.Height || decodeBytes(data, cfg, format) > maxDecode {
		return nil, errTooBig
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	dst := shrinkGray(src, maxWidth)
	if paper != 255 {
		for i, v := range dst.Pix {
			dst.Pix[i] = uint8(uint32(v) * uint32(paper) / 255)
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 75}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// shrinkGray turns a picture grey and at most maxWidth wide. Each new pixel
// is the average of the ones it replaces, so fine detail doesn't shimmer.
func shrinkGray(src image.Image, maxWidth int) *image.Gray {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if sw > maxWidth {
		dw, dh = maxWidth, max(1, sh*maxWidth/sw)
	}
	// Source column x goes into column x*dw/sw: from[i] is the first of i's.
	from := make([]int, dw+1)
	for i := range from {
		from[i] = (i*sw + dw - 1) / dw
	}
	lum := luminance(src)
	dst := image.NewGray(image.Rect(0, 0, dw, dh))
	sum := make([]uint32, dw)
	for y, j := 0, 0; j < dh; j++ {
		clear(sum)
		rows := uint32(0)
		for ; y < sh && y*dh/sh == j; y++ {
			row := lum(y)
			for i := range sum {
				n := uint32(0)
				for _, v := range row[from[i]:from[i+1]] {
					n += uint32(v)
				}
				sum[i] += n
			}
			rows++
		}
		out := dst.Pix[j*dst.Stride:]
		for i, n := range sum {
			out[i] = uint8(n / (rows * uint32(from[i+1]-from[i])))
		}
	}
	return dst
}

// luminance reads a picture a row at a time in shades of grey. The slice it
// returns is only good until the next row.
func luminance(src image.Image) func(y int) []uint8 {
	b := src.Bounds()
	w := b.Dx()
	switch m := src.(type) {
	case *image.YCbCr: // a JPEG, which stores its luminance on its own
		return func(y int) []uint8 { i := m.YOffset(b.Min.X, b.Min.Y+y); return m.Y[i : i+w] }
	case *image.Gray:
		return func(y int) []uint8 { i := m.PixOffset(b.Min.X, b.Min.Y+y); return m.Pix[i : i+w] }
	}
	at := func(x, y int) color.RGBA64 {
		r, g, b, a := src.At(x, y).RGBA()
		return color.RGBA64{uint16(r), uint16(g), uint16(b), uint16(a)}
	}
	if m, ok := src.(image.RGBA64Image); ok { // without an allocation for each pixel
		at = m.RGBA64At
	}
	row := make([]uint8, w)
	return func(y int) []uint8 {
		for x := range row {
			c := at(b.Min.X+x, b.Min.Y+y) // 16-bit, alpha-premultiplied
			// ITU-R BT.601 luma, the weights image/color's Gray model uses;
			// transparent parts show white, like the page.
			row[x] = uint8(((19595*uint32(c.R)+38470*uint32(c.G)+7471*uint32(c.B)+1<<15)>>16 + 0xffff - uint32(c.A)) >> 8)
		}
		return row
	}
}

// decodeBytes estimates the memory Go's decoders take for a picture.
func decodeBytes(data []byte, cfg image.Config, format string) int64 {
	px := int64(cfg.Width) * int64(cfg.Height)
	switch format {
	case "jpeg":
		return int64(float64(px) * jpegBytes(data, cfg.ColorModel == color.RGBAModel))
	case "gif": // the first frame, and once more to put interlaced lines in order
		return 2 * px
	}
	each := int64(4)
	switch cfg.ColorModel {
	case color.GrayModel:
		each = 1
	case color.Gray16Model:
		each = 2
	case color.NRGBA64Model, color.RGBA64Model:
		each = 8
	default:
		if _, ok := cfg.ColorModel.(color.Palette); ok {
			each = 1
		}
	}
	if len(data) > 28 && data[28] != 0 { // an interlaced PNG, put together from smaller ones
		each *= 2
	}
	return px * each
}

// jpegBytes is how many bytes decoding a JPEG takes for each pixel. It
// depends on how much smaller the colours are stored, and a progressive one's
// numbers are all kept, at four bytes each, until its end.
func jpegBytes(data []byte, rgb bool) float64 {
	const unknown = 20 // more than any
	for i := 2; i+4 <= len(data) && data[i] == 0xff; {
		marker, n := data[i+1], int(binary.BigEndian.Uint16(data[i+2:]))
		if marker == 0xff { // padding
			i++
			continue
		}
		if marker < 0xc0 || marker > 0xc2 {
			i += 2 + n
			continue
		}
		seg := data[i+4:]
		if len(seg) < 6 || len(seg) < 6+3*int(seg[5]) {
			return unknown
		}
		comps := int(seg[5])
		if comps == 1 {
			if marker == 0xc2 {
				return 5
			}
			return 1
		}
		most, all := 0, 0
		for c := range comps {
			hv := seg[6+3*c+1]
			area := int(hv>>4) * int(hv&15)
			most, all = max(most, area), all+area
		}
		if most == 0 {
			return unknown
		}
		stored := float64(all) / float64(most)
		out := stored
		if comps == 4 || rgb { // converted once more
			out = float64(comps) + 4
		}
		if marker == 0xc2 {
			out += 4 * stored
		}
		return out
	}
	return unknown
}
