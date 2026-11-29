package decoy

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"
)

var day = time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)

func byPath(fs []File) map[string]File {
	m := map[string]File{}
	for _, f := range fs {
		m[f.Path] = f
	}
	return m
}

func TestGenerateDeterministic(t *testing.T) {
	a, err := Generate(Options{Seed: "host-1", Now: day})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(Options{Seed: "host-1", Now: day})
	if len(a) != len(b) {
		t.Fatal("different file count for the same seed")
	}
	for i := range a {
		if a[i].Path != b[i].Path || !bytes.Equal(a[i].Data, b[i].Data) || !a[i].Mod.Equal(b[i].Mod) {
			t.Fatalf("%s differs for the same seed", a[i].Path)
		}
	}
}

// Two hosts never look alike: different title, colours or layout for every pair of a sample of seeds.
func TestSeedsDiffer(t *testing.T) {
	seen := map[string]string{}
	css := map[string]string{}
	for i := 0; i < 40; i++ {
		seed := "host-" + string(rune('a'+i%26)) + strings.Repeat("x", i/26)
		fs, err := Generate(Options{Seed: seed, Now: day})
		if err != nil {
			t.Fatal(err)
		}
		var idx, style string
		for _, f := range fs {
			if f.Path == "index.html" {
				idx = string(f.Data)
			}
			if strings.HasSuffix(f.Path, ".css") {
				style = string(f.Data)
			}
		}
		title := regexp.MustCompile(`<title>(.*)</title>`).FindStringSubmatch(idx)[1]
		if o, ok := seen[idx]; ok {
			t.Fatalf("seeds %s and %s give the same home page", o, seed)
		}
		if o, ok := css[style]; ok {
			t.Fatalf("seeds %s and %s give the same stylesheet", o, seed)
		}
		seen[idx], css[style] = seed, seed
		_ = title
	}
}

var (
	hrefRe = regexp.MustCompile(`(?:href|src)="(/[^"]*)"`)
	slotRe = regexp.MustCompile(`\{[a-z0-9]+\}`)
)

// Every kind: 8-12 pages, the asset set, consistent internal links, no template
// leftovers, plausible dates in the sitemap.
func TestGenerateKinds(t *testing.T) {
	for _, kind := range Kinds {
		for _, seed := range []string{"s1", "s2", "s3", "s4", "s5"} {
			fs, err := Generate(Options{Seed: seed, Kind: kind, Domain: "www.example.org", Now: day})
			if err != nil {
				t.Fatal(err)
			}
			m := byPath(fs)
			urls := map[string]bool{"/": true}
			pages, svgs := 0, 0
			for _, f := range fs {
				urls["/"+f.Path] = true
				if strings.HasSuffix(f.Path, "/index.html") {
					urls["/"+strings.TrimSuffix(f.Path, "index.html")] = true
				}
				if strings.HasSuffix(f.Path, ".html") {
					pages++
				}
				if strings.HasSuffix(f.Path, ".svg") {
					svgs++
				}
				if f.Mod.After(day.Add(24*time.Hour)) || f.Mod.Year() < 2018 {
					t.Errorf("%s/%s %s: date %s out of range", kind, seed, f.Path, f.Mod)
				}
			}
			if pages < 8 || pages > 12 {
				t.Errorf("%s/%s: %d pages", kind, seed, pages)
			}
			if svgs < 3 {
				t.Errorf("%s/%s: %d svg images", kind, seed, svgs)
			}
			for _, p := range []string{"index.html", "404.html", "robots.txt", "sitemap.xml", "favicon.ico", "favicon.svg"} {
				if _, ok := m[p]; !ok {
					t.Errorf("%s/%s: no %s", kind, seed, p)
				}
			}
			if ico := m["favicon.ico"].Data; !bytes.HasPrefix(ico, []byte{0, 0, 1, 0, 1, 0}) || !bytes.Contains(ico, []byte("\x89PNG")) {
				t.Errorf("%s/%s: favicon.ico is not an icon", kind, seed)
			}
			if !strings.Contains(string(m["robots.txt"].Data), "Sitemap: https://www.example.org/sitemap.xml") {
				t.Errorf("%s/%s: robots.txt lacks the sitemap", kind, seed)
			}
			for _, f := range fs {
				if !strings.HasSuffix(f.Path, ".html") {
					continue
				}
				s := string(f.Data)
				if slotRe.MatchString(s) || strings.Contains(strings.ToLower(s), "lorem") {
					t.Errorf("%s/%s %s: template leftover: %s", kind, seed, f.Path, slotRe.FindString(s))
				}
				if !strings.HasPrefix(s, "<!DOCTYPE html>") || !strings.Contains(s, "</html>") {
					t.Errorf("%s/%s %s: not a complete page", kind, seed, f.Path)
				}
				for _, l := range hrefRe.FindAllStringSubmatch(s, -1) {
					if !urls[l[1]] {
						t.Errorf("%s/%s %s: broken link %s", kind, seed, f.Path, l[1])
					}
				}
			}
			sm := string(m["sitemap.xml"].Data)
			for _, l := range regexp.MustCompile(`<loc>https://www\.example\.org(/[^<]*)</loc>`).FindAllStringSubmatch(sm, -1) {
				if !urls[l[1]] {
					t.Errorf("%s/%s: sitemap names %s which does not exist", kind, seed, l[1])
				}
			}
			if strings.Contains(sm, "404") {
				t.Errorf("%s/%s: the 404 page is in the sitemap", kind, seed)
			}
		}
	}
	if _, err := Generate(Options{Seed: "x", Kind: "shop"}); err == nil {
		t.Fatal("unknown kind accepted")
	}
	if _, err := Generate(Options{Seed: "x", Domain: "a b"}); err == nil {
		t.Fatal("bad domain accepted")
	}
	fs, _ := Generate(Options{Seed: "x", Now: day})
	if _, ok := byPath(fs)["sitemap.xml"]; ok {
		t.Fatal("sitemap.xml without a domain (it needs absolute URLs)")
	}
}

// A later run with the same seed keeps the older articles word for word and adds newer ones.
func TestTimelineGrows(t *testing.T) {
	for _, kind := range []string{"blog", "smallbiz", "portfolio"} {
		a, _ := Generate(Options{Seed: "grow", Kind: kind, Now: day})
		b, _ := Generate(Options{Seed: "grow", Kind: kind, Now: day.AddDate(0, 4, 0)})
		ma, mb := byPath(a), byPath(b)
		same, newer := 0, 0
		for p, f := range mb {
			if strings.HasSuffix(p, ".html") && f.Mod.After(day) && p != "index.html" {
				newer++
			}
		}
		if newer == 0 {
			t.Errorf("%s: no newer articles four months later", kind)
		}
		art := regexp.MustCompile(`(?s)<article>.*</article>`)
		for p, f := range ma {
			o, ok := mb[p]
			if x := art.Find(f.Data); ok && x != nil {
				same++
				if !bytes.Equal(x, art.Find(o.Data)) {
					t.Errorf("%s: article %s changed between runs", kind, p)
				}
			}
		}
		if kind != "smallbiz" && same == 0 {
			t.Errorf("%s: no article survived four months", kind)
		}
	}
}

func TestFixArticles(t *testing.T) {
	if got := fixArticles("a oversized tool and a sturdy one, A old map, a used bike"); got != "an oversized tool and a sturdy one, An old map, a used bike" {
		t.Fatal(got)
	}
}
