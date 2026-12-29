package geo

// The countries the app offers, in the order it lists them. Add a code here, to COUNTRIES in scripts/gen-geo-ranges.sh and run it.
// DNS: resolvers reachable from inside the country (the public ones are filtered in some), used for the country's own names.
func init() {
	public := []string{"8.8.8.8:53", "1.1.1.1:53", "9.9.9.9:53"}
	register(&Region{Code: "ir", DNS: public, suffixes: []string{"ir", "xn--mgba3a4f16a"}})
	register(&Region{Code: "cn", DNS: []string{"223.5.5.5:53", "119.29.29.29:53", "114.114.114.114:53"}, suffixes: []string{"cn", "xn--fiqs8s", "xn--fiqz9s"}})
	register(&Region{Code: "ru", DNS: []string{"77.88.8.8:53", "77.88.8.1:53", "8.8.8.8:53"}, suffixes: []string{"ru", "su", "xn--p1ai"}})
	register(&Region{Code: "by", DNS: []string{"77.88.8.8:53", "8.8.8.8:53", "1.1.1.1:53"}, suffixes: []string{"by", "xn--90ais"}})
	register(&Region{Code: "tr", DNS: public, suffixes: []string{"tr"}})
	register(&Region{Code: "pk", DNS: public, suffixes: []string{"pk"}})
	register(&Region{Code: "sa", DNS: public, suffixes: []string{"sa", "xn--mgberp4a5d4ar"}})
	register(&Region{Code: "ae", DNS: public, suffixes: []string{"ae", "xn--mgbaam7a8h"}})
	register(&Region{Code: "eg", DNS: public, suffixes: []string{"eg", "xn--wgbh1c"}})
}
