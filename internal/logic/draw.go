package logic

import (
	"bytes"
	"fmt"
	"html"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

func num(f float64) string { return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64) }

func svgShapes(b *strings.Builder, list []Shape) {
	paint := func(s Shape) string {
		out := ` fill="none"`
		if s.Fill != "" {
			out = ` fill="` + s.Fill + `"`
		}
		if s.Stroke != "" {
			out += ` stroke="` + s.Stroke + `" stroke-width="` + num(s.Width) + `"`
		}
		return out
	}
	for _, s := range list {
		switch s.Kind {
		case 'l':
			fmt.Fprintf(b, `<line x1="%s" y1="%s" x2="%s" y2="%s" stroke="%s" stroke-width="%s"/>`, num(s.X), num(s.Y), num(s.X2), num(s.Y2), s.Stroke, num(s.Width))
		case 'r':
			fmt.Fprintf(b, `<rect x="%s" y="%s" width="%s" height="%s"%s/>`, num(s.X), num(s.Y), num(s.X2), num(s.Y2), paint(s))
		case 'c':
			fmt.Fprintf(b, `<circle cx="%s" cy="%s" r="%s"%s/>`, num(s.X), num(s.Y), num(s.R), paint(s))
		case 't':
			fmt.Fprintf(b, `<text x="%s" y="%s" font-size="%s" text-anchor="middle" font-family="Arial, Helvetica, sans-serif" fill="%s">%s</text>`,
				num(s.X), num(s.Y+s.R*0.36), num(s.R), s.Fill, html.EscapeString(s.Text))
		}
	}
}

// SVG draws the board. An interactive one has every look of every spot in it,
// with all but the current ones hidden, for the page's script (scene.js).
func (s *Scene) SVG(label, state string, wrong map[int]bool, interactive bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="scene" viewBox="0 0 %s %s" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="%s" data-drag="%s">`,
		num(s.W), num(s.H), html.EscapeString(label), num(s.Drag))
	svgShapes(&b, s.Base)
	lit := s.lit(state)
	// Glows and halos of every spot go under all the looks.
	for i, p := range s.Spots {
		for _, l := range []struct {
			class string
			show  bool
			what  []Shape
		}{{"glow", lit[i], p.Glow}, {"halo", wrong[i], p.Halo}} {
			if len(l.what) == 0 || !l.show && (!interactive || l.class == "halo") {
				continue
			}
			hide := ""
			if !l.show {
				hide = " hidden"
			}
			fmt.Fprintf(&b, `<g class="%s%s" data-for="%d">`, l.class, hide, i)
			svgShapes(&b, l.what)
			b.WriteString(`</g>`)
		}
	}
	for i, p := range s.Spots {
		at := int(state[i] - '0')
		if !interactive {
			if at > 0 {
				svgShapes(&b, p.Looks[at-1])
			}
			continue
		}
		var hits, lights []string
		for _, h := range p.Hit {
			hits = append(hits, num(h[0])+" "+num(h[1])+" "+num(h[2])+" "+num(h[3]))
		}
		for _, l := range p.Lights {
			lights = append(lights, strconv.Itoa(l))
		}
		fmt.Fprintf(&b, `<g class="spot" data-hit="%s"`, strings.Join(hits, ";"))
		if len(lights) > 0 {
			fmt.Fprintf(&b, ` data-lights="%s"`, strings.Join(lights, " "))
		}
		b.WriteString(`>`)
		for n, look := range p.Looks {
			b.WriteString(`<g`)
			if n+1 != at {
				b.WriteString(` class="hidden"`)
			}
			b.WriteString(`>`)
			svgShapes(&b, look)
			b.WriteString(`</g>`)
		}
		b.WriteString(`</g>`)
	}
	svgShapes(&b, s.Top)
	b.WriteString(`</svg>`)
	return b.String()
}

var sans = sync.OnceValues(func() (*opentype.Font, error) { return opentype.Parse(goregular.TTF) })

// PNG draws the board as a picture, width pixels wide.
func (s *Scene) PNG(width int, state string, wrong map[int]bool) ([]byte, error) {
	k := float64(width) / s.W
	img := image.NewRGBA(image.Rect(0, 0, width, int(math.Ceil(s.H*k))))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	list := append([]Shape{}, s.Base...)
	lit := s.lit(state)
	for i, p := range s.Spots {
		if lit[i] {
			list = append(list, p.Glow...)
		}
		if wrong[i] {
			list = append(list, p.Halo...)
		}
	}
	for i, p := range s.Spots {
		if at := int(state[i] - '0'); at > 0 {
			list = append(list, p.Looks[at-1]...)
		}
	}
	list = append(list, s.Top...)
	f, err := sans()
	if err != nil {
		return nil, err
	}
	for _, sh := range list {
		if err := paintShape(img, f, sh, k); err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	err = png.Encode(&out, img)
	return out.Bytes(), err
}

func paintShape(img *image.RGBA, f *opentype.Font, s Shape, k float64) error {
	fill := func(colour string, points ...float64) {
		// Only the part of the picture it covers, as most shapes are small.
		box := image.Rectangle{Min: image.Pt(math.MaxInt32, math.MaxInt32)}
		for i := 0; i < len(points); i += 2 {
			x, y := points[i]*k, points[i+1]*k
			box.Min.X, box.Min.Y = min(box.Min.X, int(math.Floor(x))), min(box.Min.Y, int(math.Floor(y)))
			box.Max.X, box.Max.Y = max(box.Max.X, int(math.Ceil(x))), max(box.Max.Y, int(math.Ceil(y)))
		}
		if box.Empty() {
			return
		}
		r := vector.NewRasterizer(box.Dx(), box.Dy())
		for i := 0; i < len(points); i += 2 {
			x, y := float32(points[i]*k-float64(box.Min.X)), float32(points[i+1]*k-float64(box.Min.Y))
			if i == 0 {
				r.MoveTo(x, y)
			} else {
				r.LineTo(x, y)
			}
		}
		r.ClosePath()
		r.Draw(img, box, image.NewUniform(rgb(colour)), image.Point{})
	}
	round := func(radius float64, colour string) {
		var p []float64
		for i := range 40 {
			sin, cos := math.Sincos(float64(i) * math.Pi / 20)
			p = append(p, s.X+radius*cos, s.Y+radius*sin)
		}
		fill(colour, p...)
	}
	switch s.Kind {
	case 'l':
		l := math.Hypot(s.X2-s.X, s.Y2-s.Y)
		if l == 0 {
			return nil
		}
		w := max(s.Width, 1/k) / 2 // at least a pixel
		nx, ny := -(s.Y2-s.Y)/l*w, (s.X2-s.X)/l*w
		fill(s.Stroke, s.X+nx, s.Y+ny, s.X2+nx, s.Y2+ny, s.X2-nx, s.Y2-ny, s.X-nx, s.Y-ny)
	case 'r':
		fill(s.Fill, s.X, s.Y, s.X+s.X2, s.Y, s.X+s.X2, s.Y+s.Y2, s.X, s.Y+s.Y2)
	case 'c':
		if s.Stroke != "" {
			round(s.R+s.Width/2, s.Stroke)
			round(s.R-s.Width/2, s.Fill)
		} else {
			round(s.R, s.Fill)
		}
	case 't':
		face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: s.R * k, DPI: 72, Hinting: font.HintingFull})
		if err != nil {
			return err
		}
		defer face.Close()
		d := font.Drawer{Dst: img, Src: image.NewUniform(rgb(s.Fill)), Face: face}
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(s.X*k*64) - d.MeasureString(s.Text)/2, Y: fixed.Int26_6((s.Y + s.R*0.36) * k * 64)}
		d.DrawString(s.Text)
	}
	return nil
}

func rgb(hex string) color.RGBA {
	n, _ := strconv.ParseUint(strings.TrimPrefix(hex, "#"), 16, 32)
	return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 255}
}
