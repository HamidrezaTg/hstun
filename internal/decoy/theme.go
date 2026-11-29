package decoy

import (
	"fmt"
	"math"
	"strings"
)

// theme is the look of one site: colours, fonts, layout, class and file names.
type theme struct {
	hue, sat               int
	dark                   bool
	bg, fg, muted, accent  string
	accent2, border, panel string
	body, head             string // font stacks
	layout                 int    // 0 centred header, 1 split header, 2 sidebar
	width, size, radius    int
	line                   float64
	pretty                 bool // /about/ instead of /about.html
	css, img               string
	cls                    map[string]string
	dateStyle              int
}

var fontStacks = []string{
	`Georgia, "Times New Roman", serif`,
	`"Iowan Old Style", "Palatino Linotype", Palatino, serif`,
	`system-ui, -apple-system, "Segoe UI", Roboto, sans-serif`,
	`"Helvetica Neue", Arial, sans-serif`,
	`Charter, "Bitstream Charter", "Sitka Text", Cambria, serif`,
	`Verdana, Geneva, sans-serif`,
	`"Gill Sans", "Gill Sans MT", Calibri, sans-serif`,
}

var classNames = map[string][]string{
	"header": {"site-header", "masthead", "top", "banner", "head"},
	"nav":    {"site-nav", "menu", "nav", "links", "primary-nav"},
	"main":   {"content", "main", "page", "container", "body"},
	"footer": {"site-footer", "foot", "colophon", "bottom", "footer"},
	"list":   {"post-list", "entries", "articles", "index-list", "feed"},
	"card":   {"card", "tile", "item", "box"},
	"grid":   {"grid", "gallery", "cards", "tiles"},
	"meta":   {"meta", "byline", "date", "post-meta", "muted"},
	"brand":  {"brand", "logo", "site-title", "home-link", "name"},
	"wrap":   {"wrap", "layout", "shell", "frame"},
	"hero":   {"hero", "banner-image", "feature", "lead-image"},
}

func hex(h, s, l float64) string {
	h = math.Mod(h, 360) / 360
	s, l = s/100, l/100
	f := func(n float64) int {
		k := math.Mod(n+h*12, 12)
		a := s * math.Min(l, 1-l)
		return int(math.Round(255 * (l - a*math.Max(-1, math.Min(math.Min(k-3, 9-k), 1)))))
	}
	return fmt.Sprintf("#%02x%02x%02x", f(0), f(8), f(4))
}

func newTheme(r *rng) theme {
	t := theme{hue: r.intn(360), sat: r.between(35, 70), dark: r.chance(18)}
	h, s := float64(t.hue), float64(t.sat)
	h2 := h + float64(r.between(30, 180))
	if t.dark {
		t.bg, t.fg, t.muted = hex(h, 18, float64(r.between(8, 13))), hex(h, 12, 88), hex(h, 10, 64)
		t.accent, t.accent2 = hex(h, s, float64(r.between(62, 72))), hex(h2, s, 62)
		t.border, t.panel = hex(h, 14, 24), hex(h, 16, 16)
	} else {
		t.bg, t.fg, t.muted = hex(h, float64(r.between(10, 35)), float64(r.between(96, 99))), hex(h, 15, float64(r.between(10, 20))), hex(h, 10, 40)
		t.accent, t.accent2 = hex(h, s, float64(r.between(28, 40))), hex(h2, s, 45)
		t.border, t.panel = hex(h, 15, 86), hex(h, 20, 93)
	}
	t.body = r.pick(fontStacks)
	t.head = t.body
	if r.chance(50) {
		t.head = r.pick(fontStacks)
	}
	t.layout = r.intn(3)
	t.width = 640 + 20*r.intn(18)
	t.size = r.between(16, 19)
	t.radius = r.pick2([]int{0, 2, 4, 6, 8, 12})
	t.line = 1.45 + float64(r.intn(7))*0.05
	t.pretty = r.chance(45)
	t.css = r.pick([]string{"style.css", "main.css", "site.css", "screen.css", "css/style.css", "assets/site.css"})
	t.img = r.pick([]string{"img", "images", "assets", "static", "media"})
	t.cls = map[string]string{}
	for _, k := range []string{"header", "nav", "main", "footer", "list", "card", "grid", "meta", "brand", "wrap", "hero"} {
		t.cls[k] = r.pick(classNames[k])
	}
	t.dateStyle = r.intn(4)
	return t
}

func (r *rng) pick2(xs []int) int { return xs[r.intn(len(xs))] }

func (t theme) stylesheet() string {
	c := t.cls
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f, a...) }
	w("/* %s */\n", strings.TrimSuffix(t.css[strings.LastIndexByte(t.css, '/')+1:], ".css"))
	w(":root {\n  --bg: %s;\n  --fg: %s;\n  --muted: %s;\n  --accent: %s;\n  --accent-2: %s;\n  --border: %s;\n  --panel: %s;\n}\n", t.bg, t.fg, t.muted, t.accent, t.accent2, t.border, t.panel)
	w("* { box-sizing: border-box; }\nhtml { font-size: %dpx; }\n", t.size)
	w("body {\n  margin: 0;\n  background: var(--bg);\n  color: var(--fg);\n  font-family: %s;\n  line-height: %.2f;\n}\n", t.body, t.line)
	w("h1, h2, h3 { font-family: %s; line-height: 1.25; }\nh1 { font-size: %.2frem; margin: 1.2rem 0 .8rem; }\nh2 { font-size: %.2frem; margin-top: 2rem; }\n", t.head, 1.7+float64(t.size%3)*0.15, 1.25+float64(t.width%3)*0.05)
	w("a { color: var(--accent); }\na:hover { color: var(--accent-2); }\nimg { max-width: 100%%; height: auto; }\n")
	w("figure { margin: 1.5rem 0; }\nfigure img { border-radius: %dpx; display: block; }\n", t.radius)
	w("pre { background: var(--panel); padding: .8rem 1rem; overflow-x: auto; border-radius: %dpx; }\ncode { font-family: ui-monospace, Menlo, Consolas, monospace; font-size: .9em; }\n", t.radius)
	w("table { border-collapse: collapse; width: 100%%; }\nth, td { text-align: left; padding: .4rem .6rem; border-bottom: 1px solid var(--border); }\n")
	w("blockquote { margin: 1rem 0; padding-left: 1rem; border-left: 3px solid var(--accent); color: var(--muted); }\n")
	w(".%s { color: var(--muted); font-size: .9rem; }\n", c["meta"])
	w(".%s { list-style: none; padding: 0; }\n.%s li { margin: 0 0 1.1rem; }\n", c["list"], c["list"])
	w(".%s { display: flex; align-items: center; gap: .5rem; font-weight: bold; text-decoration: none; color: var(--fg); }\n", c["brand"])
	w(".%s a { margin-right: 1rem; text-decoration: none; }\n.%s a[aria-current] { text-decoration: underline; }\n", c["nav"], c["nav"])
	w(".%s { display: grid; grid-template-columns: repeat(auto-fill, minmax(%dpx, 1fr)); gap: 1rem; }\n", c["grid"], 200+20*(t.width%4))
	w(".%s { display: block; background: var(--panel); border-radius: %dpx; padding: .5rem; text-decoration: none; }\n.%s span { display: block; padding: .4rem .2rem; }\n", c["card"], t.radius, c["card"])
	w(".%s { width: 100%%; border-radius: %dpx; }\n", c["hero"], t.radius)
	switch t.layout {
	case 0:
		w(".%s { text-align: center; padding: 2rem 1rem 1rem; border-bottom: 1px solid var(--border); }\n.%s { justify-content: center; font-size: 1.4rem; }\n.%s { margin-top: .8rem; }\n", c["header"], c["brand"], c["nav"])
		w(".%s { max-width: %dpx; margin: 0 auto; padding: 1rem; }\n", c["main"], t.width)
	case 1:
		w(".%s { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; max-width: %dpx; margin: 0 auto; padding: 1.2rem 1rem; }\n", c["header"], t.width+120)
		w(".%s { max-width: %dpx; margin: 0 auto; padding: 0 1rem 2rem; }\n", c["main"], t.width)
	case 2:
		w(".%s { display: flex; max-width: %dpx; margin: 0 auto; gap: 2.5rem; padding: 1.5rem 1rem; }\n", c["wrap"], t.width+260)
		w(".%s { flex: 0 0 200px; }\n.%s a { display: block; margin: .4rem 0; }\n.%s { flex: 1; min-width: 0; }\n", c["header"], c["nav"], c["main"])
		w("@media (max-width: 720px) { .%s { display: block; } }\n", c["wrap"])
	}
	w(".%s { color: var(--muted); font-size: .85rem; text-align: center; padding: 2rem 1rem; border-top: 1px solid var(--border); }\n", c["footer"])
	return b.String()
}
