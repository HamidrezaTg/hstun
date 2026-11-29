package decoy

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
)

type picture struct {
	path, svg string
	mod       time.Time
}

// picture makes one SVG illustration (a landscape, shapes or waves in the
// site's colours), registers it and returns its URL.
func (g *gen) picture(r *rng, name string) string {
	t := g.th
	w, h := 640, 360
	if name == "hero" {
		w, h = 960, 320
	}
	hue := float64(t.hue)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d">`+"\n", w, h, w, h)
	switch r.intn(3) {
	case 0: // landscape: sky, sun, hills
		fmt.Fprintf(&b, `<defs><linearGradient id="s" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="%s"/><stop offset="1" stop-color="%s"/></linearGradient></defs>`+"\n", hex(hue+200, 50, 80), hex(hue+20, 60, 90))
		fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="url(#s)"/>`+"\n", w, h)
		fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s"/>`+"\n", r.between(w/5, 4*w/5), r.between(h/6, h/3), r.between(22, 46), hex(hue+40, 85, 70))
		layers := r.between(2, 4)
		for i := 0; i < layers; i++ {
			base := h/2 + i*h/(2*layers) + r.between(0, 20)
			pts := []string{fmt.Sprintf("0,%d", h)}
			steps := r.between(4, 8)
			for s := 0; s <= steps; s++ {
				pts = append(pts, fmt.Sprintf("%d,%d", s*w/steps, base-r.between(0, h/5)))
			}
			pts = append(pts, fmt.Sprintf("%d,%d", w, h))
			fmt.Fprintf(&b, `<polygon points="%s" fill="%s"/>`+"\n", strings.Join(pts, " "), hex(hue+float64(i*12), float64(t.sat)*0.6, float64(55-i*12)))
		}
	case 1: // shapes on a grid
		fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`+"\n", w, h, t.panel)
		cols, rows := r.between(5, 9), r.between(3, 5)
		cw, rh := w/cols, h/rows
		for y := 0; y < rows; y++ {
			for x := 0; x < cols; x++ {
				c := hex(hue+float64(r.between(-30, 60)), float64(t.sat), float64(r.between(35, 75)))
				cx, cy := x*cw+cw/2, y*rh+rh/2
				switch r.intn(4) {
				case 0:
					fmt.Fprintf(&b, `<circle cx="%d" cy="%d" r="%d" fill="%s"/>`+"\n", cx, cy, r.between(rh/6, rh/3), c)
				case 1:
					s := r.between(rh/4, rh/2)
					fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" rx="%d" fill="%s"/>`+"\n", cx-s/2, cy-s/2, s, s, t.radius, c)
				case 2:
					s := r.between(rh/4, rh/2)
					fmt.Fprintf(&b, `<polygon points="%d,%d %d,%d %d,%d" fill="%s"/>`+"\n", cx, cy-s/2, cx+s/2, cy+s/2, cx-s/2, cy+s/2, c)
				}
			}
		}
	default: // waves
		fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/>`+"\n", w, h, hex(hue, 30, 92))
		n := r.between(4, 7)
		for i := 0; i < n; i++ {
			y0 := float64(h) * (0.25 + 0.6*float64(i)/float64(n))
			amp, per, ph := float64(r.between(8, 30)), float64(r.between(120, 320)), float64(r.intn(100))
			var d strings.Builder
			fmt.Fprintf(&d, "M0 %d", h)
			for x := 0; x <= w; x += 16 {
				fmt.Fprintf(&d, " L%d %s", x, strconv.FormatFloat(y0+amp*math.Sin((float64(x)+ph)/per*2*math.Pi), 'f', 1, 64))
			}
			fmt.Fprintf(&d, " L%d %d Z", w, h)
			fmt.Fprintf(&b, `<path d="%s" fill="%s" fill-opacity="0.8"/>`+"\n", d.String(), hex(hue+float64(i*8), float64(t.sat), float64(70-i*7)))
		}
	}
	b.WriteString("</svg>\n")
	p := path.Join(t.img, name+".svg")
	g.pictures = append(g.pictures, picture{path: p, svg: b.String(), mod: g.founded.AddDate(0, 0, len(g.pictures)*17+3)})
	return "/" + p
}

// diagram is a boxes-and-arrows picture for documentation sites.
func (g *gen) diagram() string {
	t := g.th
	labels := []string{"input", g.tool, "output"}
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="200" viewBox="0 0 640 200">` + "\n")
	fmt.Fprintf(&b, `<rect width="640" height="200" fill="%s"/>`+"\n", t.panel)
	for i, l := range labels {
		x := 30 + i*210
		fill := t.bg
		if i == 1 {
			fill = t.accent
		}
		fmt.Fprintf(&b, `<rect x="%d" y="60" width="160" height="80" rx="%d" fill="%s" stroke="%s"/>`+"\n", x, t.radius, fill, t.border)
		tc := t.fg
		if i == 1 {
			tc = t.bg
		}
		fmt.Fprintf(&b, `<text x="%d" y="106" font-family="sans-serif" font-size="18" text-anchor="middle" fill="%s">%s</text>`+"\n", x+80, tc, esc(l))
		if i < 2 {
			fmt.Fprintf(&b, `<path d="M%d 100 H%d M%d 92 L%d 100 L%d 108" stroke="%s" stroke-width="3" fill="none"/>`+"\n", x+165, x+205, x+197, x+205, x+197, t.muted)
		}
	}
	b.WriteString("</svg>\n")
	p := path.Join(t.img, "overview.svg")
	g.pictures = append(g.pictures, picture{path: p, svg: b.String(), mod: g.founded.AddDate(0, 0, 9)})
	return "/" + p
}

// logo is a simple mark (no text) in the accent colour.
func (g *gen) logo(size int) string {
	t := g.th
	r := newRNG(g.o.Seed, "logo")
	s := float64(size)
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 64 64">`, size, size)
	shape := r.intn(3)
	switch shape {
	case 0:
		fmt.Fprintf(&b, `<circle cx="32" cy="32" r="30" fill="%s"/>`, t.accent)
	case 1:
		fmt.Fprintf(&b, `<rect x="2" y="2" width="60" height="60" rx="%d" fill="%s"/>`, 4+t.radius, t.accent)
	default:
		fmt.Fprintf(&b, `<polygon points="32,2 62,32 32,62 2,32" fill="%s"/>`, t.accent)
	}
	switch r.intn(3) {
	case 0:
		fmt.Fprintf(&b, `<circle cx="32" cy="32" r="%d" fill="%s"/>`, r.between(9, 15), t.bg)
	case 1:
		fmt.Fprintf(&b, `<path d="M14 44 L28 24 L36 34 L42 28 L52 44 Z" fill="%s"/>`, t.bg)
	default:
		fmt.Fprintf(&b, `<rect x="20" y="20" width="24" height="24" rx="3" fill="%s"/><rect x="27" y="27" width="10" height="10" fill="%s"/>`, t.bg, t.accent2)
	}
	_ = s
	b.WriteString("</svg>\n")
	return b.String()
}

// icon is favicon.ico: a 32x32 PNG inside an ICO container, a disc in the accent colour.
func (g *gen) icon() []byte {
	parse := func(h string) color.NRGBA {
		v, _ := strconv.ParseUint(strings.TrimPrefix(h, "#"), 16, 32)
		return color.NRGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}
	}
	acc, bg := parse(g.th.accent), parse(g.th.bg)
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	inner := float64(newRNG(g.o.Seed, "icon").between(4, 8))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			d := math.Hypot(float64(x)-15.5, float64(y)-15.5)
			switch {
			case d <= inner:
				img.Set(x, y, bg)
			case d <= 15:
				img.Set(x, y, acc)
			case d <= 16:
				c := acc
				c.A = uint8(255 * (16 - d))
				img.Set(x, y, c)
			}
		}
	}
	var p bytes.Buffer
	_ = png.Encode(&p, img)
	var b bytes.Buffer
	_ = binary.Write(&b, binary.LittleEndian, []uint16{0, 1, 1})                 // ICONDIR: reserved, type icon, one image
	b.Write([]byte{32, 32, 0, 0})                                                // width, height, colours, reserved
	_ = binary.Write(&b, binary.LittleEndian, []uint16{1, 32})                   // planes, bits per pixel
	_ = binary.Write(&b, binary.LittleEndian, []uint32{uint32(p.Len()), 6 + 16}) // size, offset
	b.Write(p.Bytes())
	return b.Bytes()
}
