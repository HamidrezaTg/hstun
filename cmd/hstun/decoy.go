package main

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"hstun/internal/decoy"
)

// runDecoy writes a generated decoy website (hstun-ctl decoy regenerate and the installer call it).
func runDecoy(args []string) {
	fs := flag.NewFlagSet("decoy", flag.ExitOnError)
	out := fs.String("out", "", "directory to write the site to")
	seed := fs.String("seed", "", "any text; the same seed gives the same site (default: this host's name and machine id)")
	kind := fs.String("kind", "", "site type: "+strings.Join(decoy.Kinds, ", ")+" (default: picked from the seed)")
	domain := fs.String("domain", "", "the site's domain, for sitemap.xml, robots.txt and the contact address (optional)")
	date := fs.String("date", "", "generate as of this day, YYYY-MM-DD (default: today)")
	replace := fs.Bool("replace", false, "replace an existing directory that hstun generated (the old content is kept as DIR.prev)")
	force := fs.Bool("force", false, "with -replace: also replace a directory hstun did not generate (no "+decoy.Marker+" file)")
	mark := fs.Bool("mark", false, "only write the "+decoy.Marker+" file into -out (a site an older hstun generated) and exit")
	list := fs.Bool("list", false, "print the files with their sizes")
	_ = fs.Parse(args)
	if *out == "" {
		fatal(fmt.Errorf("decoy needs -out DIR"))
	}
	if *mark {
		if err := decoy.CheckDir(*out); err != nil {
			fatal(err)
		}
		if err := decoy.MarkGenerated(*out); err != nil {
			fatal(err)
		}
		return
	}
	o := decoy.Options{Seed: *seed, Kind: *kind, Domain: *domain}
	if o.Seed == "" {
		o.Seed = decoy.HostSeed()
	}
	if *date != "" {
		t, err := time.Parse("2006-01-02", *date)
		if err != nil {
			fatal(fmt.Errorf("-date: %w", err))
		}
		o.Now = t
	}
	files, err := decoy.Generate(o)
	if err != nil {
		fatal(err)
	}
	if st, err := os.Stat(*out); err == nil && !*replace {
		ents, _ := os.ReadDir(*out)
		if !st.IsDir() || len(ents) > 0 {
			fatal(fmt.Errorf("%s exists; use -replace to swap it for the new site", *out))
		}
	}
	res, err := decoy.Replace(*out, files, *force)
	if err != nil {
		fatal(err)
	}
	total := 0
	pages := 0
	for _, f := range files {
		total += len(f.Data)
		if strings.HasSuffix(f.Path, ".html") {
			pages++
		}
		if *list {
			fmt.Printf("%7d  %s\n", len(f.Data), f.Path)
		}
	}
	fmt.Printf("wrote %s: %d files, %d pages, %d bytes", *out, len(files), pages, total)
	if res.Prev != "" {
		fmt.Printf(" (previous site kept in %s)", res.Prev)
	}
	if res.Aside != "" {
		fmt.Printf(" (an older %s that hstun did not write was moved to %s)", res.Prev, res.Aside)
	}
	fmt.Println()
}
