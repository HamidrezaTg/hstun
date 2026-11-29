package decoy

import (
	"fmt"
	"html"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Kinds are the site types the generator makes.
var Kinds = []string{"blog", "docs", "portfolio", "smallbiz"}

// Options select the site. The same Options always give the same files.
type Options struct {
	Seed   string    // anything; the host's name by default (HostSeed)
	Kind   string    // one of Kinds; empty = picked from the seed
	Domain string    // optional: absolute URLs in sitemap.xml, robots.txt and the feed, and the contact address
	Now    time.Time // the day the site is generated for; zero = today
}

// File is one generated file, with the modification time it should carry.
type File struct {
	Path string // slash separated, relative ("posts/x.html")
	Data []byte
	Mod  time.Time
}

type entry struct {
	title, summary, url, file string
	body                      string // HTML
	date                      time.Time
	image                     string // url of an illustration, or ""
}

type sitePage struct {
	url, file, title, desc, body string
	mod                          time.Time
	sitemap                      bool
}

type gen struct {
	o        Options
	r        *rng
	th       theme
	kind     string
	name     string
	tagline  string
	author   string
	subj     subject
	voc      map[string][]string
	founded  time.Time
	entries  []entry
	pages    []sitePage
	files    []File
	nav      [][2]string // label, url
	section  string      // url directory of the entries
	titleCap bool
	sep      string
	doc      docsProject
	tool     string
	pictures []picture
}

// Generate builds a complete static site: 8-12 HTML pages (home, about,
// contact or the kind's equivalents, dated articles, a 404 page), one
// stylesheet, a few SVG images, favicon.svg and favicon.ico, robots.txt and
// (with a domain) sitemap.xml. The text comes from the built-in lists; dates
// lie on a timeline fixed by the seed, so a later run with the same seed keeps
// the old articles and adds newer ones, as a maintained site would.
func Generate(o Options) ([]File, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	o.Now = time.Date(o.Now.Year(), o.Now.Month(), o.Now.Day(), 0, 0, 0, 0, time.UTC)
	o.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o.Domain)), ".")
	if o.Domain != "" && !validHost(o.Domain) {
		return nil, fmt.Errorf("decoy: domain %q is not a host name", o.Domain)
	}
	g := &gen{o: o, r: newRNG(o.Seed, "site")}
	g.kind = o.Kind
	if g.kind == "" {
		g.kind = Kinds[g.r.intn(len(Kinds))]
	}
	known := false
	for _, k := range Kinds {
		known = known || k == g.kind
	}
	if !known {
		return nil, fmt.Errorf("decoy: unknown kind %q (one of %s)", g.kind, strings.Join(Kinds, ", "))
	}
	g.th = newTheme(newRNG(o.Seed, "theme"))
	g.titleCap = g.r.chance(50)
	g.sep = g.r.pick([]string{" – ", " | ", " · ", " - ", " — "})
	g.author = g.r.pick(firstNames)
	g.founded = time.Date(2018, 3, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, g.r.intn(1100))
	switch g.kind {
	case "blog":
		g.blog()
	case "docs":
		g.docs()
	case "portfolio":
		g.portfolio()
	case "smallbiz":
		g.smallbiz()
	}
	g.finish()
	return g.files, nil
}

func validHost(h string) bool {
	if len(h) > 253 || h == "" {
		return false
	}
	for _, c := range h {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') {
			return false
		}
	}
	return !strings.HasPrefix(h, ".") && !strings.Contains(h, "..")
}

func (g *gen) heading(s string) string {
	if g.titleCap {
		return titleCase(s)
	}
	return capFirst(s)
}

// url returns the address and the file of a page called name (in dir, may be "").
func (g *gen) url(dir, name string) (string, string) {
	p := path.Join(dir, name)
	if g.th.pretty {
		return "/" + p + "/", p + "/index.html"
	}
	return "/" + p + ".html", p + ".html"
}

// timeline returns n dates for entries: the newest n of a schedule that starts
// at the founding date and is fixed by the seed. all is the whole schedule up
// to today (the n dates are its tail).
func (g *gen) timeline(n, minGap, maxGap int) (dates, all []time.Time) {
	d := g.founded
	for k := 0; ; k++ {
		gr := newRNG(g.o.Seed, "gap", fmt.Sprint(k))
		d = d.AddDate(0, 0, gr.between(minGap, maxGap))
		if !d.Before(g.o.Now) {
			break
		}
		all = append(all, d)
	}
	if len(all) < n { // a date before the timeline has enough entries: space them out back from today
		all = all[:0]
		for i := n; i >= 1; i-- {
			all = append(all, g.o.Now.AddDate(0, 0, -i*(minGap+maxGap)/2))
		}
	}
	return all[len(all)-n:], all
}

// paragraph is 3-5 sentences drawn without repeats from pool (tracked in used).
func (g *gen) paragraph(r *rng, pool []string, used map[int]bool) string {
	n := r.between(3, 5)
	var s []string
	for len(s) < n {
		i := r.intn(len(pool))
		if used[i] && len(used) < len(pool) {
			continue
		}
		used[i] = true
		s = append(s, capFirst(r.fill(pool[i], g.voc)))
	}
	return strings.Join(s, " ")
}

// dated sets {season} and {month} to those of d (or the month before) while
// an entry dated d is written, so a post from November does not talk about spring.
func (g *gen) dated(d time.Time) func() {
	save := g.voc
	v := map[string][]string{}
	for k, x := range save {
		v[k] = x
	}
	v["season"] = []string{[]string{"winter", "winter", "spring", "spring", "spring", "summer", "summer", "summer", "autumn", "autumn", "autumn", "winter"}[d.Month()-1]}
	v["month"] = []string{d.Month().String(), d.AddDate(0, -1, 0).Month().String()}
	g.voc = v
	return func() { g.voc = save }
}

func esc(s string) string { return html.EscapeString(s) }

func (g *gen) date(t time.Time) string {
	switch g.th.dateStyle {
	case 0:
		return t.Format("2 January 2006")
	case 1:
		return t.Format("January 2, 2006")
	case 2:
		return t.Format("2006-01-02")
	}
	return t.Format("2 Jan 2006")
}

func timeTag(t time.Time, label string) string {
	return `<time datetime="` + t.Format("2006-01-02") + `">` + esc(label) + `</time>`
}

// article writes the body of one dated entry.
func (g *gen) article(r *rng, pool []string, e *entry, list []string) {
	used := map[int]bool{}
	var b strings.Builder
	first := g.paragraph(r, pool, used)
	e.summary = strings.TrimSpace(strings.SplitAfter(first, ". ")[0])
	b.WriteString("<p>" + esc(first) + "</p>\n")
	if e.image != "" {
		b.WriteString(`<figure><img src="` + e.image + `" alt="" width="640" height="360"></figure>` + "\n")
	}
	paras := r.between(2, 4)
	for i := 0; i < paras; i++ {
		if i == 1 && r.chance(60) {
			b.WriteString("<h2>" + esc(g.heading(r.pick([]string{"What I changed", "The details", "What went wrong", "A few notes", "How it went", "Next steps", "In practice"}))) + "</h2>\n")
		}
		if i == 1 && len(list) > 0 && r.chance(55) {
			b.WriteString("<ul>\n")
			for _, it := range r.sample(list, r.between(3, 4)) {
				b.WriteString("<li>" + esc(capFirst(r.fill(it, g.voc))) + "</li>\n")
			}
			b.WriteString("</ul>\n")
		}
		b.WriteString("<p>" + esc(g.paragraph(r, pool, used)) + "</p>\n")
	}
	e.body = b.String()
}

var listItems = []string{"{verb} the {noun} before anything else", "keep the {tool} within reach", "write down what you changed", "check the {noun} again the next day", "do not rush the {noun}", "a {adj} {tool} is enough to start", "{verb} in small steps", "leave time for the {noun}"}

func (g *gen) addPage(p sitePage) { p.sitemap = true; g.pages = append(g.pages, p) }

func (g *gen) entryPages(kindLabel string) {
	for _, e := range g.entries {
		body := `<article>` + "\n<h1>" + esc(e.title) + "</h1>\n" + `<p class="` + g.th.cls["meta"] + `">` + timeTag(e.date, g.date(e.date)) + "</p>\n" + e.body + "</article>\n"
		g.addPage(sitePage{url: e.url, file: e.file, title: e.title, desc: e.summary, body: body, mod: e.date})
	}
	_ = kindLabel
}

func (g *gen) entryList(es []entry, withSummary bool) string {
	var b strings.Builder
	b.WriteString(`<ul class="` + g.th.cls["list"] + `">` + "\n")
	for i := len(es) - 1; i >= 0; i-- {
		e := es[i]
		b.WriteString(`<li><a href="` + e.url + `">` + esc(e.title) + `</a> <span class="` + g.th.cls["meta"] + `">` + timeTag(e.date, g.date(e.date)) + "</span>")
		if withSummary {
			b.WriteString("<br>" + esc(e.summary))
		}
		b.WriteString("</li>\n")
	}
	b.WriteString("</ul>\n")
	return b.String()
}

func (g *gen) newest() time.Time { return g.entries[len(g.entries)-1].date }

func (g *gen) contactBody(intro string) string {
	addr := "hello at this site's domain"
	if g.o.Domain != "" {
		user := g.r.pick([]string{"hello", "mail", "contact", strings.ToLower(g.author)})
		addr = user + " at " + g.o.Domain
	}
	return "<h1>" + esc(g.heading("contact")) + "</h1>\n<p>" + esc(intro) + "</p>\n<p>" + esc("Email: "+addr+".") + "</p>\n"
}

// ---- kinds ----

func (g *gen) blog() {
	g.subj = blogSubjects[g.r.intn(len(blogSubjects))]
	g.voc = g.subj.vocab()
	g.name = titleCase(g.r.fill(g.r.pick(siteNamePatterns), map[string][]string{"site": g.subj.site, "adj": []string{"quiet", "slow", "small", "weekend", "early", "patient", "muddy", "little"}, "friend": {g.author}}))
	g.tagline = g.r.pick(g.subj.about)
	g.section = g.r.pick([]string{"posts", "blog", "notes", "journal"})
	n := g.r.between(4, 6)
	dates, all := g.timeline(n, 9, 45)
	// a title that an earlier post (on the whole schedule, listed or not) already had: this one's address carries its month
	seen := map[string]bool{}
	slugs := map[time.Time]string{}
	for _, d := range all {
		er := newRNG(g.o.Seed, "entry", d.Format("20060102"))
		undo := g.dated(d)
		slug := slugify(g.heading(er.fill(er.pick(blogTitles), g.voc)))
		undo()
		if seen[slug] {
			slugs[d] = slug + "-" + d.Format("2006-01")
		} else {
			slugs[d] = slug
		}
		seen[slug] = true
	}
	for _, d := range dates {
		er := newRNG(g.o.Seed, "entry", d.Format("20060102"))
		undo := g.dated(d)
		t := g.heading(er.fill(er.pick(blogTitles), g.voc))
		slug := slugs[d]
		e := entry{title: t, date: d}
		e.url, e.file = g.url(g.section, slug)
		if er.chance(40) {
			e.image = g.picture(er, "post-"+d.Format("20060102"), d)
		}
		g.article(er, blogSentences, &e, listItems)
		undo()
		g.entries = append(g.entries, e)
	}
	archive := g.r.pick([]string{"archive", "all-posts", "index-of-posts"})
	au, af := g.url("", archive)
	abu, abf := g.url("", "about")
	cu, cf := g.url("", "contact")
	g.nav = [][2]string{{"Home", "/"}, {g.heading(g.r.pick([]string{"archive", "all posts", "writing"})), au}, {"About", abu}, {"Contact", cu}}
	g.entryPages("post")
	banner := g.picture(newRNG(g.o.Seed, "banner"), "header", g.founded.AddDate(0, 0, 12))
	home := `<img class="` + g.th.cls["hero"] + `" src="` + banner + `" alt="" width="960" height="320">` + "\n<h1>" + esc(g.name) + "</h1>\n<p>" + esc(g.tagline) + "</p>\n<h2>" + esc(g.heading(g.r.pick([]string{"recent posts", "latest", "new here"}))) + "</h2>\n" + g.entryList(g.entries, true)
	g.addPage(sitePage{url: "/", file: "index.html", title: g.name, desc: g.tagline, body: home, mod: g.newest()})
	g.addPage(sitePage{url: au, file: af, title: g.heading("archive"), desc: "All posts on " + g.name + ".", body: "<h1>" + esc(g.heading("archive")) + "</h1>\n" + g.entryList(g.entries, false), mod: g.newest()})
	ar := newRNG(g.o.Seed, "about")
	about := "<h1>" + esc(g.heading("about")) + "</h1>\n<p>" + esc("Hello, I am "+g.author+". "+g.tagline) + "</p>\n<p>" + esc(g.paragraph(ar, blogSentences, map[int]bool{})) + "</p>\n<p>" + esc(fmt.Sprintf("I started this site in %d to keep my notes on %s in one place.", g.founded.Year(), g.subj.name)) + "</p>\n"
	g.addPage(sitePage{url: abu, file: abf, title: g.heading("about"), desc: "About " + g.name + ".", body: about, mod: g.entries[0].date})
	g.addPage(sitePage{url: cu, file: cf, title: g.heading("contact"), desc: "How to reach " + g.author + ".", body: g.contactBody("I am happy to hear from readers, although replies can take a few days."), mod: g.founded.AddDate(0, 2, 0)})
}

func (g *gen) portfolio() {
	g.subj = portfolioSubjects[g.r.intn(len(portfolioSubjects))]
	g.voc = g.subj.vocab()
	g.name = g.author + " " + g.r.pick([]string{"", "A. ", "M. ", "J. ", "R. "})
	g.name = strings.Join(strings.Fields(g.name+" "+g.r.pick(g.subj.site)), " ")
	g.tagline = g.r.pick(g.subj.about)
	g.section = g.r.pick([]string{"work", "projects", "portfolio"})
	n := g.r.between(4, 6)
	dates, _ := g.timeline(n, 30, 80)
	for _, d := range dates {
		er := newRNG(g.o.Seed, "entry", d.Format("20060102"))
		undo := g.dated(d)
		t := g.heading(er.fill(er.pick(portfolioTitles), g.voc))
		e := entry{title: t, date: d}
		e.url, e.file = g.url(g.section, slugify(t)+"-"+fmt.Sprint(d.Year()))
		e.image = g.picture(er, "project-"+d.Format("20060102"), d)
		g.article(er, blogSentences, &e, nil)
		undo()
		g.entries = append(g.entries, e)
	}
	abu, abf := g.url("", "about")
	cu, cf := g.url("", "contact")
	g.nav = [][2]string{{g.heading("work"), "/"}, {"About", abu}, {"Contact", cu}}
	g.entryPages("project")
	var b strings.Builder
	b.WriteString("<h1>" + esc(g.name) + "</h1>\n<p>" + esc(g.tagline) + "</p>\n" + `<div class="` + g.th.cls["grid"] + `">` + "\n")
	for i := len(g.entries) - 1; i >= 0; i-- {
		e := g.entries[i]
		b.WriteString(`<a class="` + g.th.cls["card"] + `" href="` + e.url + `"><img src="` + e.image + `" alt="" width="320" height="180"><span>` + esc(e.title) + "</span></a>\n")
	}
	b.WriteString("</div>\n")
	g.addPage(sitePage{url: "/", file: "index.html", title: g.name, desc: g.tagline, body: b.String(), mod: g.newest()})
	ar := newRNG(g.o.Seed, "about")
	clients := ar.sample(g.subj.client, 4)
	about := "<h1>" + esc(g.heading("about")) + "</h1>\n<p>" + esc(g.tagline+" "+g.paragraph(ar, blogSentences, map[int]bool{})) + "</p>\n<h2>" + esc(g.heading("selected clients")) + "</h2>\n<ul>\n"
	for _, c := range clients {
		about += "<li>" + esc(capFirst(c)) + "</li>\n"
	}
	about += "</ul>\n"
	g.addPage(sitePage{url: abu, file: abf, title: g.heading("about"), desc: "About " + g.name + ".", body: about, mod: g.entries[1].date})
	g.addPage(sitePage{url: cu, file: cf, title: g.heading("contact"), desc: "Commissions and enquiries.", body: g.contactBody("I take on a small number of commissions each year. Tell me a little about the project and the timeline."), mod: g.entries[0].date})
}

func (g *gen) smallbiz() {
	g.subj = bizSubjects[g.r.intn(len(bizSubjects))]
	g.voc = g.subj.vocab()
	g.name = g.r.pick([]string{g.author + "'s ", "The ", "Northside ", "Riverside ", "Old Town ", "Market Street ", "Hillside ", ""}) + g.r.pick(g.subj.site)
	g.tagline = g.r.pick(g.subj.about)
	g.section = "news"
	n := g.r.between(3, 5)
	dates, _ := g.timeline(n, 25, 70)
	for _, d := range dates {
		er := newRNG(g.o.Seed, "entry", d.Format("20060102"))
		undo := g.dated(d)
		t := g.heading(er.fill(er.pick(bizNewsTitles), g.voc))
		e := entry{title: t, date: d}
		e.url, e.file = g.url(g.section, slugify(t)+"-"+d.Format("2006-01"))
		used := map[int]bool{}
		p1 := g.paragraph(er, bizSentences, used)
		e.summary = strings.TrimSpace(strings.SplitAfter(p1, ". ")[0])
		e.body = "<p>" + esc(p1) + "</p>\n<p>" + esc(g.paragraph(er, bizSentences, used)) + "</p>\n"
		undo()
		g.entries = append(g.entries, e)
	}
	su, sf := g.url("", "services")
	nu, nf := g.url("", "news")
	abu, abf := g.url("", "about")
	cu, cf := g.url("", "contact")
	g.nav = [][2]string{{"Home", "/"}, {g.heading("services"), su}, {"News", nu}, {"About", abu}, {"Contact", cu}}
	g.entryPages("news")
	hero := g.picture(g.r, "hero", g.founded.AddDate(0, 0, 12))
	sr := newRNG(g.o.Seed, "services")
	services := sr.sample(g.subj.service, sr.between(3, len(g.subj.service)))
	var sv strings.Builder
	sv.WriteString("<h1>" + esc(g.heading("services")) + "</h1>\n")
	for _, s := range services {
		sv.WriteString("<h2>" + esc(g.heading(s)) + "</h2>\n<p>" + esc(capFirst(sr.fill(sr.pick(bizSentences), g.voc))+" "+capFirst(sr.fill(sr.pick(bizSentences), g.voc))) + "</p>\n")
	}
	sv.WriteString("<p>" + esc("Prices depend on the job; ask us for a quote.") + "</p>\n")
	hours := g.hours()
	home := `<img class="` + g.th.cls["hero"] + `" src="` + hero + `" alt="" width="960" height="320">` + "\n<h1>" + esc(g.name) + "</h1>\n<p>" + esc(g.tagline+" "+g.paragraph(newRNG(g.o.Seed, "home"), bizSentences, map[int]bool{})) + "</p>\n<h2>" + esc(g.heading("what we do")) + "</h2>\n<ul>\n"
	for _, s := range services {
		home += `<li><a href="` + su + `">` + esc(g.heading(s)) + "</a></li>\n"
	}
	home += "</ul>\n<h2>" + esc(g.heading("latest news")) + "</h2>\n" + g.entryList(g.entries[len(g.entries)-2:], false) + "<h2>" + esc(g.heading("opening hours")) + "</h2>\n" + hours
	g.addPage(sitePage{url: "/", file: "index.html", title: g.name, desc: g.tagline, body: home, mod: g.newest()})
	g.addPage(sitePage{url: su, file: sf, title: g.heading("services"), desc: "What " + g.name + " offers.", body: sv.String(), mod: g.entries[0].date})
	g.addPage(sitePage{url: nu, file: nf, title: "News", desc: "News from " + g.name + ".", body: "<h1>News</h1>\n" + g.entryList(g.entries, true), mod: g.newest()})
	ar := newRNG(g.o.Seed, "about")
	about := "<h1>" + esc(g.heading("about us")) + "</h1>\n<p>" + esc(fmt.Sprintf("%s opened in %d. %s", g.name, g.founded.Year(), g.tagline)) + "</p>\n<p>" + esc(g.paragraph(ar, bizSentences, map[int]bool{})) + "</p>\n"
	g.addPage(sitePage{url: abu, file: abf, title: g.heading("about us"), desc: "About " + g.name + ".", body: about, mod: g.founded.AddDate(0, 4, 0)})
	g.addPage(sitePage{url: cu, file: cf, title: g.heading("contact"), desc: "Opening hours and how to reach us.", body: g.contactBody("The easiest way to reach us is by email; we usually answer within a day.") + "<h2>" + esc(g.heading("opening hours")) + "</h2>\n" + hours, mod: g.entries[len(g.entries)-2].date})
}

func (g *gen) hours() string {
	r := newRNG(g.o.Seed, "hours")
	open := r.between(7, 10)
	closeAt := r.between(16, 19)
	first := r.pick([]string{"Monday", "Tuesday"})
	sat := fmt.Sprintf("%d:00–%d:00", open+1, r.between(13, 16))
	return "<ul>\n<li>" + esc(fmt.Sprintf("%s to Friday: %d:00–%d:00", first, open, closeAt)) + "</li>\n<li>" + esc("Saturday: "+sat) + "</li>\n<li>" + esc("Sunday and public holidays: closed") + "</li>\n</ul>\n"
}

var docOptions = [][2]string{
	{"output_dir", "where results are written"}, {"dry_run", "print what would happen without changing anything"}, {"log_level", "how much is logged: error, warn, info or debug"},
	{"workers", "how many {objects} are processed at the same time"}, {"exclude", "patterns of files to skip"}, {"date_format", "the format used in file names"},
	{"keep_original", "keep the original {objects} next to the results"}, {"color", "colour in the terminal output: auto, always or never"},
	{"timeout", "how long to wait before giving up"}, {"cache_dir", "where temporary data is kept between runs"},
}

var docCommands = [][2]string{
	{"init", "create a configuration file with the defaults"}, {"run", "process {input} once"}, {"check", "report problems without changing anything"},
	{"list", "show the {objects} it knows about"}, {"clean", "remove temporary files"}, {"export", "write the {objects} to a single file"},
	{"watch", "keep running and process new {objects} as they appear"}, {"status", "show what the last run did"},
}

var docChanges = []string{"Fixed a crash when {input} is empty.", "Added the `--{flag}` option.", "Faster handling of large numbers of {objects}.", "Clearer error messages when the configuration file has a typo.",
	"The `{cmd} {sub}` command now honours `{opt}`.", "Documentation: more examples on the configuration page.", "Fixed the progress output on narrow terminals.", "Dropped support for very old configuration files.",
	"Fixed a rare problem with {objects} whose names contain spaces.", "Smaller binaries for every platform.", "The default for `{opt}` is now safer."}

var docFAQ = [][2]string{
	{"Is it free?", "Yes. {tool} is free software under the MIT licence."},
	{"Does it change my {objects}?", "Only when you ask it to. Run with `dry_run = true` first to see what would happen."},
	{"Which systems does it run on?", "Linux, macOS and Windows. It is a single program without dependencies."},
	{"Can I use it in a script?", "Yes. It exits with a non-zero status when something fails, and `--quiet` keeps the output short."},
	{"Where are the settings stored?", "In a plain text file; `{cmd} init` writes one with the defaults and comments."},
	{"How do I report a problem?", "Send an email with the version (`{cmd} --version`) and the output of the failing command."},
}

func (g *gen) docs() {
	g.doc = docsProjects[g.r.intn(len(docsProjects))]
	g.tool = g.r.pick(toolPre) + g.r.pick(toolPost)
	cmd := strings.ToLower(g.tool)
	g.name = g.tool
	g.tagline = g.tool + " " + g.doc.what + "."
	g.section = "docs"
	g.voc = map[string][]string{"input": {g.doc.input}, "objects": {g.doc.objects}, "object": {g.doc.object}, "tool": {g.tool}, "cmd": {cmd}}
	for _, o := range docOptions {
		g.voc["opt"] = append(g.voc["opt"], o[0])
		g.voc["flag"] = append(g.voc["flag"], strings.ReplaceAll(o[0], "_", "-"))
	}
	for _, c := range docCommands {
		g.voc["cmd"] = append(g.voc["cmd"], cmd+" "+c[0])
	}
	g.voc["cmd"] = g.voc["cmd"][:1] // {cmd} is the program, {sub} one of its commands
	for _, c := range docCommands {
		g.voc["sub"] = append(g.voc["sub"], c[0])
	}
	n := g.r.between(5, 9)
	rel, _ := g.timeline(n, 20, 75)
	major, minor, patch := 1, g.r.between(0, 6), 0
	var cl strings.Builder
	cl.WriteString("<h1>" + esc(g.heading("changelog")) + "</h1>\n")
	versions := make([]string, len(rel))
	for i, d := range rel {
		cr := newRNG(g.o.Seed, "release", d.Format("20060102"))
		switch {
		case i == 0:
		case cr.chance(8):
			major, minor, patch = major+1, 0, 0
		case cr.chance(40):
			minor, patch = minor+1, 0
		default:
			patch++
		}
		versions[i] = fmt.Sprintf("%d.%d.%d", major, minor, patch)
	}
	for i := len(rel) - 1; i >= 0; i-- {
		cr := newRNG(g.o.Seed, "release", rel[i].Format("20060102"))
		cl.WriteString("<h2>" + versions[i] + " <small>" + timeTag(rel[i], g.date(rel[i])) + "</small></h2>\n<ul>\n")
		for _, c := range cr.sample(docChanges, cr.between(2, 4)) {
			cl.WriteString("<li>" + code(esc(cr.fill(c, g.voc))) + "</li>\n")
		}
		cl.WriteString("</ul>\n")
	}
	latest := versions[len(versions)-1]
	type dp struct{ slug, title string }
	all := []dp{{"getting-started", "getting started"}, {"configuration", "configuration"}, {"commands", "commands"}, {"troubleshooting", "troubleshooting"}, {"faq", "frequently asked questions"}}
	keep := g.r.between(4, 5)
	order := map[string]int{}
	for i, d := range all {
		order[d.slug] = i
	}
	docs := append([]dp{all[0]}, sampleOf(newRNG(g.o.Seed, "docs"), all[1:], keep-1)...)
	sort.SliceStable(docs, func(i, j int) bool { return order[docs[i].slug] < order[docs[j].slug] })
	clu, clf := g.url("", "changelog")
	abu, abf := g.url("", "about")
	g.nav = [][2]string{{"Overview", "/"}}
	urls := map[string]string{}
	for _, d := range docs {
		u, _ := g.url(g.section, d.slug)
		urls[d.slug] = u
		if len(g.nav) < 4 {
			g.nav = append(g.nav, [2]string{g.heading(strings.Fields(d.title)[0]), u})
		}
	}
	g.nav = append(g.nav, [2]string{g.heading("changelog"), clu}, [2]string{"About", abu})
	fill := func(s string) string { return newRNG(g.o.Seed, s).fill(s, g.voc) }
	for i, d := range docs {
		u, f := g.url(g.section, d.slug)
		mod := rel[(i*3+1)%len(rel)]
		var b strings.Builder
		b.WriteString("<h1>" + esc(g.heading(d.title)) + "</h1>\n")
		switch d.slug {
		case "getting-started":
			b.WriteString("<p>" + esc(g.tagline+" This page shows how to install it and run it on "+g.doc.input+" for the first time.") + "</p>\n<h2>" + esc(g.heading("install")) + "</h2>\n<p>Download the archive for your system from the changelog page, unpack it and put the program somewhere on your <code>PATH</code>. Check that it runs:</p>\n<pre><code>$ " + cmd + " --version\n" + cmd + " " + latest + "</code></pre>\n<h2>" + esc(g.heading("first run")) + "</h2>\n<p>Create a configuration file with the defaults, then try a dry run:</p>\n<pre><code>$ " + cmd + " init\n$ " + cmd + " run --dry-run</code></pre>\n<p>" + esc("When the output looks right, run it again without --dry-run. Nothing is deleted unless you ask for it.") + "</p>\n")
		case "configuration":
			b.WriteString("<p>" + esc(fill("The configuration is a plain text file. {tool} looks for it in the current directory first, then in your home directory.")) + "</p>\n<table>\n<tr><th>Setting</th><th>Meaning</th></tr>\n")
			for _, o := range sampleOf(newRNG(g.o.Seed, "opts"), docOptions, 6) {
				b.WriteString("<tr><td><code>" + o[0] + "</code></td><td>" + esc(capFirst(fill(o[1]))) + "</td></tr>\n")
			}
			b.WriteString("</table>\n<pre><code># " + cmd + ".conf\noutput_dir = \"out\"\nworkers = 4\ndry_run = false</code></pre>\n")
		case "commands":
			b.WriteString("<p>" + esc("Every command accepts --help for the full list of options.") + "</p>\n<dl>\n")
			for _, c := range sampleOf(newRNG(g.o.Seed, "cmds"), docCommands, 6) {
				b.WriteString("<dt><code>" + cmd + " " + c[0] + "</code></dt><dd>" + esc(capFirst(fill(c[1]))) + ".</dd>\n")
			}
			b.WriteString("</dl>\n")
		case "troubleshooting":
			b.WriteString("<h2>" + esc(g.heading("nothing happens")) + "</h2>\n<p>" + esc(fill("Check that {input} is where the configuration says it is; run {cmd} check to see the paths it uses.")) + "</p>\n<h2>" + esc(g.heading("it is slow")) + "</h2>\n<p>" + esc(fill("Lower the number of workers on a small machine, or exclude {objects} you do not need.")) + "</p>\n<h2>" + esc(g.heading("permission denied")) + "</h2>\n<p>" + esc("The program needs to read the input and write to the output directory. It never needs to run as root.") + "</p>\n")
		case "faq":
			for _, q := range docFAQ {
				b.WriteString("<h2>" + esc(fill(q[0])) + "</h2>\n<p>" + code(esc(fill(q[1]))) + "</p>\n")
			}
		}
		b.WriteString(`<p class="` + g.th.cls["meta"] + `">Last updated ` + timeTag(mod, g.date(mod)) + "</p>\n")
		g.addPage(sitePage{url: u, file: f, title: g.heading(d.title), desc: g.tagline, body: b.String(), mod: mod})
	}
	diagram := g.diagram()
	home := "<h1>" + esc(g.tool) + "</h1>\n<p>" + esc(g.tagline) + "</p>\n" + `<img src="` + diagram + `" alt="" width="640" height="200">` + "\n<p>" + esc("The current version is "+latest+", released on "+g.date(rel[len(rel)-1])+".") + "</p>\n<h2>" + esc(g.heading("documentation")) + "</h2>\n<ul>\n"
	for _, d := range docs {
		home += `<li><a href="` + urls[d.slug] + `">` + esc(g.heading(d.title)) + "</a></li>\n"
	}
	home += "</ul>\n<pre><code>$ " + cmd + " run</code></pre>\n"
	g.addPage(sitePage{url: "/", file: "index.html", title: g.tool + g.sep + capFirst(g.doc.what), desc: g.tagline, body: home, mod: rel[len(rel)-1]})
	g.addPage(sitePage{url: clu, file: clf, title: g.heading("changelog"), desc: "Release notes for " + g.tool + ".", body: cl.String(), mod: rel[len(rel)-1]})
	about := "<h1>" + esc(g.heading("about")) + "</h1>\n<p>" + esc(fmt.Sprintf("%s is maintained by %s in spare time since %d. It is free software under the MIT licence.", g.tool, g.author, g.founded.Year())) + "</p>\n<p>" + esc("Questions and bug reports are welcome by email. Please include the version and the command you ran.") + "</p>\n" + g.contactBody("For anything else, write a short email.")
	g.addPage(sitePage{url: abu, file: abf, title: g.heading("about"), desc: "About " + g.tool + ".", body: strings.Replace(about, "<h1>Contact</h1>", "<h2>Contact</h2>", 1), mod: rel[0]})
	g.entries = make([]entry, len(rel))
	for i, d := range rel {
		g.entries[i].date = d
	}
}

// code turns `x` spans into <code>x</code> (input is already escaped).
func code(s string) string {
	for {
		i := strings.IndexByte(s, '`')
		if i < 0 {
			return s
		}
		j := strings.IndexByte(s[i+1:], '`')
		if j < 0 {
			return s
		}
		s = s[:i] + "<code>" + s[i+1:i+1+j] + "</code>" + s[i+2+j:]
	}
}

// sampleOf returns k distinct elements of xs in random order.
func sampleOf[T any](r *rng, xs []T, k int) []T {
	c := append([]T(nil), xs...)
	for i := len(c) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		c[i], c[j] = c[j], c[i]
	}
	if k < len(c) {
		c = c[:k]
	}
	return c
}

// ---- assembly ----

func (g *gen) add(p string, data []byte, mod time.Time) {
	g.files = append(g.files, File{Path: p, Data: data, Mod: mod.Add(time.Duration(newRNG(g.o.Seed, "mtime", p).between(8*60, 20*60)) * time.Minute)})
}

func (g *gen) finish() {
	last := g.newest()
	notFound := "<h1>" + esc(g.heading(g.r.pick([]string{"page not found", "nothing here", "not found"}))) + "</h1>\n<p>" + esc(g.r.pick([]string{"The page you asked for does not exist, or it has moved.", "Sorry, there is no page at this address.", "This address does not lead anywhere, perhaps the link is old."})) + "</p>\n<p><a href=\"/\">" + esc(g.r.pick([]string{"Back to the home page", "Go to the start page", "Home"})) + "</a></p>\n"
	g.pages = append(g.pages, sitePage{url: "/404.html", file: "404.html", title: "404 Not Found", desc: "", body: notFound, mod: g.founded.AddDate(0, 1, 0)})
	for _, p := range g.pages {
		g.add(p.file, []byte(g.layout(p)), p.mod)
	}
	g.add(g.th.css, []byte(g.th.stylesheet()), g.entries[0].date)
	g.add("favicon.svg", []byte(g.logo(64)), g.founded)
	g.add("favicon.ico", g.icon(), g.founded)
	g.add(path.Join(g.th.img, "logo.svg"), []byte(g.logo(48)), g.founded)
	for _, pic := range g.pictures {
		g.add(pic.path, []byte(pic.svg), pic.mod)
	}
	robots := g.r.pick([]string{"User-agent: *\nDisallow:\n", "User-agent: *\nAllow: /\n"})
	if g.o.Domain != "" {
		robots += "\nSitemap: https://" + g.o.Domain + "/sitemap.xml\n"
		var sm strings.Builder
		sm.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
		ps := append([]sitePage(nil), g.pages...)
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].url < ps[j].url })
		for _, p := range ps {
			if !p.sitemap {
				continue
			}
			sm.WriteString("  <url><loc>https://" + g.o.Domain + p.url + "</loc><lastmod>" + p.mod.Format("2006-01-02") + "</lastmod></url>\n")
		}
		sm.WriteString("</urlset>\n")
		g.add("sitemap.xml", []byte(sm.String()), last)
		if g.kind == "blog" {
			g.add("feed.xml", []byte(g.feed()), last)
		}
	}
	g.add("robots.txt", []byte(robots), g.founded)
	sort.Slice(g.files, func(i, j int) bool { return g.files[i].Path < g.files[j].Path })
}

func (g *gen) feed() string {
	var b strings.Builder
	base := "https://" + g.o.Domain
	b.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<feed xmlns=\"http://www.w3.org/2005/Atom\">\n  <title>" + esc(g.name) + "</title>\n  <link href=\"" + base + "/\"/>\n  <id>" + base + "/</id>\n  <updated>" + g.newest().Format(time.RFC3339) + "</updated>\n  <author><name>" + esc(g.author) + "</name></author>\n")
	for i := len(g.entries) - 1; i >= 0; i-- {
		e := g.entries[i]
		b.WriteString("  <entry>\n    <title>" + esc(e.title) + "</title>\n    <link href=\"" + base + e.url + "\"/>\n    <id>" + base + e.url + "</id>\n    <updated>" + e.date.Format(time.RFC3339) + "</updated>\n    <summary>" + esc(e.summary) + "</summary>\n  </entry>\n")
	}
	b.WriteString("</feed>\n")
	return b.String()
}

func (g *gen) layout(p sitePage) string {
	c := g.th.cls
	title := p.title
	if p.url != "/" {
		title += g.sep + g.name
	}
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>" + esc(title) + "</title>\n")
	if p.desc != "" {
		b.WriteString("<meta name=\"description\" content=\"" + esc(p.desc) + "\">\n")
	}
	b.WriteString("<link rel=\"stylesheet\" href=\"/" + g.th.css + "\">\n<link rel=\"icon\" href=\"/favicon.svg\" type=\"image/svg+xml\">\n<link rel=\"icon\" href=\"/favicon.ico\" sizes=\"32x32\">\n")
	if g.kind == "blog" && g.o.Domain != "" {
		b.WriteString("<link rel=\"alternate\" type=\"application/atom+xml\" title=\"" + esc(g.name) + "\" href=\"/feed.xml\">\n")
	}
	b.WriteString("</head>\n<body>\n")
	nav := `<nav class="` + c["nav"] + `">`
	for i, n := range g.nav {
		if i > 0 {
			nav += " "
		}
		cur := ""
		if n[1] == p.url {
			cur = ` aria-current="page"`
		}
		nav += `<a href="` + n[1] + `"` + cur + `>` + esc(n[0]) + `</a>`
	}
	nav += "</nav>"
	brand := `<a class="` + c["brand"] + `" href="/"><img src="/` + path.Join(g.th.img, "logo.svg") + `" alt="" width="32" height="32"> ` + esc(g.name) + `</a>`
	if g.th.layout == 2 {
		b.WriteString(`<div class="` + c["wrap"] + `">` + "\n<aside class=\"" + c["header"] + "\">" + brand + "\n" + nav + "</aside>\n")
	} else {
		b.WriteString(`<header class="` + c["header"] + `">` + brand + "\n" + nav + "</header>\n")
	}
	b.WriteString(`<main class="` + c["main"] + `">` + "\n" + p.body + "</main>\n")
	if g.th.layout == 2 {
		b.WriteString("</div>\n")
	}
	years := fmt.Sprint(g.founded.Year())
	if g.o.Now.Year() > g.founded.Year() {
		years += "–" + fmt.Sprint(g.o.Now.Year())
	}
	owner := g.author
	if g.kind == "smallbiz" {
		owner = g.name
	}
	b.WriteString(`<footer class="` + c["footer"] + `"><p>© ` + years + " " + esc(owner) + "</p></footer>\n</body>\n</html>\n")
	return b.String()
}

// WriteDir writes files below dir (created if needed) with their modification times.
func WriteDir(dir string, files []File) error {
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, f.Data, 0o644); err != nil {
			return err
		}
		if err := os.Chmod(p, 0o644); err != nil {
			return err
		}
		if err := os.Chtimes(p, f.Mod, f.Mod); err != nil {
			return err
		}
	}
	return nil
}

// HostSeed is the default seed: this host's name and machine id, so every host
// gets its own site and the same host keeps it across restarts.
func HostSeed() string {
	h, _ := os.Hostname()
	id, _ := os.ReadFile("/etc/machine-id")
	return h + "/" + strings.TrimSpace(string(id))
}
