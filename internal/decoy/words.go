package decoy

import "strings"

// The word and phrase lists the generator builds its text from. Everything is
// written for this package (no text from real sites). Templates use {slots};
// see rng.fill. Verbs are "base|-ing|past".

// subject is what a site is about. Blog, portfolio and small-business sites use
// the same shape with different lists.
type subject struct {
	name    string   // short description, used in "about" text
	site    []string // words for the site name
	about   []string // first person (blog, portfolio) or "we" (business) sentences
	noun    []string
	tool    []string
	verb    []string
	place   []string
	service []string // smallbiz: services offered; portfolio: deliverables
	client  []string // smallbiz: customers; portfolio: clients
}

var blogSubjects = []subject{
	{name: "vegetable gardening",
		site:  []string{"Garden", "Allotment", "Seedbed", "Potting Shed", "Raised Beds", "Back Plot", "Compost Heap"},
		about: []string{"I grow vegetables on a small plot behind the house and write down what works.", "This is a record of a small vegetable garden, kept mostly so I stop repeating my own mistakes.", "I have been growing food in a few raised beds for some years now, with mixed but improving results."},
		noun:  []string{"tomato bed", "compost", "soil", "seed tray", "bean row", "garlic patch", "rhubarb", "leek seedling", "squash plant", "mulch", "water butt", "greenhouse shelf", "onion set", "potato crop", "herb border"},
		tool:  []string{"hand trowel", "garden fork", "hoe", "watering can", "pair of secateurs", "wheelbarrow", "soil thermometer", "cold frame", "rake"},
		verb:  []string{"sow|sowing|sowed", "prune|pruning|pruned", "water|watering|watered", "transplant|transplanting|transplanted", "harvest|harvesting|harvested", "weed|weeding|weeded", "dig|digging|dug", "mulch|mulching|mulched", "thin|thinning|thinned"},
		place: []string{"greenhouse", "back corner of the plot", "shed", "kitchen windowsill", "far bed", "shady side of the fence"}},
	{name: "cycling",
		site:  []string{"Saddle", "Spoke", "Gravel Road", "Long Ride", "Chainring", "Headwind", "Back Roads"},
		about: []string{"I ride a steel touring bike on weekends and keep notes on routes, repairs and kit.", "Mostly commuting, sometimes longer rides; this is where I write about both.", "I started cycling to work years ago and never really stopped."},
		noun:  []string{"rear wheel", "chain", "brake pad", "gear cable", "saddle height", "tyre pressure", "pannier rack", "headset", "bottom bracket", "handlebar tape", "climb", "descent", "route", "front light", "mudguard"},
		tool:  []string{"chain checker", "track pump", "set of hex keys", "spoke key", "torque wrench", "tyre lever", "work stand", "patch kit"},
		verb:  []string{"ride|riding|rode", "adjust|adjusting|adjusted", "replace|replacing|replaced", "clean|cleaning|cleaned", "climb|climbing|climbed", "pack|packing|packed", "true|truing|trued", "grease|greasing|greased"},
		place: []string{"hall cupboard", "valley road", "canal path", "hill above town", "garage", "coast road"}},
	{name: "bread baking",
		site:  []string{"Crumb", "Loaf", "Sourdough", "Proving Drawer", "Bakehouse", "Flour Bin", "Crust"},
		about: []string{"I bake most of our bread at home and write about the loaves, good and bad.", "A home baker's notebook: starters, flours, ovens and the occasional disaster.", "I took up baking one long winter and it turned into a weekly habit."},
		noun:  []string{"starter", "dough", "crust", "crumb", "rye loaf", "proofing basket", "levain", "flour blend", "baking stone", "hydration", "dutch oven", "overnight rise", "scoring pattern", "wholemeal loaf"},
		tool:  []string{"bench scraper", "kitchen scale", "lame", "probe thermometer", "banneton", "mixing bowl", "oven thermometer", "proving box"},
		verb:  []string{"knead|kneading|kneaded", "shape|shaping|shaped", "bake|baking|baked", "fold|folding|folded", "feed|feeding|fed", "proof|proofing|proofed", "score|scoring|scored", "mix|mixing|mixed"},
		place: []string{"kitchen", "warm spot above the fridge", "oven", "pantry", "cold larder", "back step"}},
	{name: "woodworking",
		site:  []string{"Workbench", "Shavings", "Dovetail", "Sawdust", "Joinery", "Plane & Chisel", "Timber Yard"},
		about: []string{"I make small furniture with hand tools in a single-car garage.", "Notes from a hobby workshop: projects, jigs, sharpening and the odd failure.", "I learned woodworking late and slowly; this is the slow version written down."},
		noun:  []string{"oak board", "drawer front", "mortise", "tenon", "glue-up", "finish", "edge joint", "table leg", "workbench top", "cherry offcut", "shelf bracket", "end grain", "panel", "frame"},
		tool:  []string{"block plane", "marking gauge", "tenon saw", "chisel", "sharpening stone", "bench vice", "square", "router plane", "card scraper"},
		verb:  []string{"plane|planing|planed", "saw|sawing|sawed", "sharpen|sharpening|sharpened", "glue|gluing|glued", "sand|sanding|sanded", "mark|marking|marked", "fit|fitting|fitted", "flatten|flattening|flattened"},
		place: []string{"garage", "workshop", "timber merchant", "bench by the window", "back yard", "loft"}},
	{name: "film photography",
		site:  []string{"Darkroom", "Contact Sheet", "Half Frame", "Silver Grain", "Light Meter", "Long Exposure", "Negatives"},
		about: []string{"I shoot film with a couple of old cameras and develop most of it myself.", "Notes on film, cameras and developing at home, written for my own reference.", "This started as a list of film and developer combinations and grew from there."},
		noun:  []string{"roll of film", "negative", "contact sheet", "developer", "fixer", "shutter", "light meter", "lens", "print", "test strip", "exposure", "grain", "street scene", "portrait"},
		tool:  []string{"changing bag", "developing tank", "film scanner", "loupe", "enlarger", "tripod", "cable release", "thermometer"},
		verb:  []string{"shoot|shooting|shot", "develop|developing|developed", "scan|scanning|scanned", "meter|metering|metered", "print|printing|printed", "load|loading|loaded", "focus|focusing|focused", "dry|drying|dried"},
		place: []string{"bathroom", "harbour", "old market", "spare room", "park", "station"}},
	{name: "birdwatching",
		site:  []string{"Hedgerow", "Field Guide", "Dawn Chorus", "Wader", "Bird Hide", "Flyway", "Binocular"},
		about: []string{"I walk the same few local patches most weeks and write down what I see.", "Mostly local birding, a notebook, and a pair of binoculars older than some of my readers.", "A patch list, kept up more or less faithfully."},
		noun:  []string{"heron", "wren", "goldfinch", "kestrel", "redstart", "flock of lapwings", "song thrush", "patch list", "migration", "nest box", "feeder", "estuary", "reed bed", "dawn walk"},
		tool:  []string{"pair of binoculars", "notebook", "field guide", "telescope", "camera", "sound recorder"},
		verb:  []string{"watch|watching|watched", "count|counting|counted", "spot|spotting|spotted", "record|recording|recorded", "walk|walking|walked", "listen|listening|listened", "identify|identifying|identified"},
		place: []string{"estuary", "reed bed", "old quarry", "edge of the wood", "river path", "local reservoir"}},
	{name: "amateur astronomy",
		site:  []string{"Night Sky", "Clear Skies", "Star Party", "Dark Site", "Eyepiece", "Meridian", "Observing Log"},
		about: []string{"I observe from a suburban back garden with a modest telescope and a lot of patience.", "An observing log, written mostly on cloudy nights.", "Astronomy from a light-polluted town, with the occasional trip somewhere darker."},
		noun:  []string{"eyepiece", "star chart", "planet", "double star", "galaxy", "cluster", "mount", "finder scope", "dew shield", "observing session", "moon", "nebula", "red torch"},
		tool:  []string{"refractor", "star atlas", "planisphere", "collimation cap", "folding chair", "filter"},
		verb:  []string{"observe|observing|observed", "align|aligning|aligned", "sketch|sketching|sketched", "track|tracking|tracked", "collimate|collimating|collimated", "log|logging|logged", "find|finding|found"},
		place: []string{"back garden", "hill outside town", "patio", "dark site", "roof terrace", "field gate"}},
	{name: "home coffee",
		site:  []string{"Morning Cup", "Grinder", "Pour Over", "Second Cup", "Roast", "Kettle", "Filter"},
		about: []string{"I make coffee at home, badly at first, and these are the notes that helped.", "A small notebook on brewing, grinding and the occasional home roast.", "I write about the coffee I make before work, which is most of the coffee I drink."},
		noun:  []string{"grind size", "brew ratio", "filter paper", "bean", "roast", "bloom", "kettle", "water", "espresso shot", "milk jug", "aeropress", "moka pot", "cupping"},
		tool:  []string{"hand grinder", "gooseneck kettle", "scale", "timer", "dripper", "tamper", "refractometer"},
		verb:  []string{"brew|brewing|brewed", "grind|grinding|ground", "roast|roasting|roasted", "taste|tasting|tasted", "pour|pouring|poured", "weigh|weighing|weighed", "dial in|dialling in|dialled in"},
		place: []string{"kitchen counter", "office", "café round the corner", "balcony", "camp stove", "market"}},
	{name: "hiking",
		site:  []string{"Trail", "Ridge Line", "Footpath", "Summit Log", "Waymark", "Long Walk", "Contour"},
		about: []string{"I walk in the hills whenever I can and keep notes on routes and gear.", "Day walks, the odd overnight, and a lot of map reading.", "This is a walking diary, nothing more ambitious than that."},
		noun:  []string{"ridge", "footpath", "map", "boot", "rucksack", "stream crossing", "summit", "bothy", "rain jacket", "route", "descent", "stile", "trail"},
		tool:  []string{"compass", "walking pole", "head torch", "stove", "water filter", "map case", "first aid kit"},
		verb:  []string{"walk|walking|walked", "climb|climbing|climbed", "pack|packing|packed", "navigate|navigating|navigated", "camp|camping|camped", "plan|planning|planned", "wade|wading|waded"},
		place: []string{"valley", "high ridge", "forest track", "lakeshore", "moor", "car park at the bottom"}},
	{name: "aquarium keeping",
		site:  []string{"Tank Notes", "Planted Tank", "Freshwater", "Shrimp Tank", "Aquascape", "Water Column"},
		about: []string{"I keep a few planted freshwater tanks and write about plants, fish and water.", "Notes from a small fish room: maintenance, plants and livestock.", "Two tanks, a lot of plants and a logbook."},
		noun:  []string{"filter", "water change", "moss", "stem plant", "shrimp colony", "substrate", "light schedule", "algae", "driftwood", "test kit", "heater", "carpet plant"},
		tool:  []string{"siphon", "pair of tweezers", "bucket", "drop checker", "timer plug", "glass scraper"},
		verb:  []string{"trim|trimming|trimmed", "plant|planting|planted", "test|testing|tested", "clean|cleaning|cleaned", "dose|dosing|dosed", "cycle|cycling|cycled", "rescape|rescaping|rescaped"},
		place: []string{"living room", "fish room", "hallway", "study", "spare bedroom"}},
}

var portfolioSubjects = []subject{
	{name: "illustration",
		site:    []string{"Studio", "Ink", "Drawings", "Sketchbook", "Line Work", "Paper"},
		about:   []string{"I am an illustrator working on editorial pieces, packaging and the occasional book.", "I draw for magazines, small publishers and anyone who needs a picture to explain something."},
		noun:    []string{"line drawing", "colour palette", "sketch", "composition", "texture", "character", "thumbnail", "final artwork", "spread", "cover"},
		tool:    []string{"brush pen", "tablet", "sketchbook", "scanner", "set of gouache paints"},
		verb:    []string{"draw|drawing|drew", "sketch|sketching|sketched", "ink|inking|inked", "colour|colouring|coloured", "revise|revising|revised"},
		place:   []string{"studio", "library", "train", "kitchen table"},
		service: []string{"editorial illustration", "book cover", "packaging illustration", "map illustration", "poster series", "set of spot illustrations"},
		client:  []string{"a regional magazine", "a small press", "a tea company", "a museum shop", "a cycling festival", "a children's charity", "a community radio station"}},
	{name: "product design",
		site:    []string{"Design Office", "Prototype", "Form", "Objects", "Workshop", "Projects"},
		about:   []string{"I design small household objects and the packaging they come in.", "Industrial designer, mostly furniture and kitchenware for small manufacturers."},
		noun:    []string{"prototype", "material sample", "sketch model", "drawing set", "hinge", "handle", "colour finish", "production run", "tolerance", "mould"},
		tool:    []string{"foam cutter", "3D printer", "calliper", "lathe", "sketchbook"},
		verb:    []string{"design|designing|designed", "prototype|prototyping|prototyped", "test|testing|tested", "refine|refining|refined", "measure|measuring|measured"},
		place:   []string{"workshop", "factory floor", "studio", "client's kitchen"},
		service: []string{"desk lamp", "kitchen utensil set", "stackable stool", "plant pot range", "coat hook", "bottle opener", "storage box"},
		client:  []string{"a furniture maker", "a kitchenware brand", "a design shop", "a ceramics workshop", "a hotel group", "a start-up"}},
	{name: "architectural photography",
		site:    []string{"Frames", "Facade", "Elevation", "Light & Space", "Interiors", "Photographs"},
		about:   []string{"I photograph buildings and interiors for architects and builders.", "Architectural and interior photography, mostly for small practices."},
		noun:    []string{"facade", "stairwell", "interior", "evening light", "wide view", "detail shot", "courtyard", "roofline", "shadow", "elevation"},
		tool:    []string{"tilt-shift lens", "tripod", "colour checker", "flash", "drone"},
		verb:    []string{"photograph|photographing|photographed", "light|lighting|lit", "frame|framing|framed", "edit|editing|edited", "scout|scouting|scouted"},
		place:   []string{"site", "studio", "rooftop", "street"},
		service: []string{"house extension", "library refurbishment", "school building", "office interior", "timber cabin", "restaurant fit-out"},
		client:  []string{"a small architecture practice", "a builder", "a housing cooperative", "an interior designer", "a primary school", "a holiday let owner"}},
	{name: "type and graphic design",
		site:    []string{"Studio", "Type & Image", "Graphic Works", "Letterforms", "Grid", "Print"},
		about:   []string{"I design identities, books and signs, with a soft spot for typography.", "Graphic designer working mostly in print, sometimes on screens."},
		noun:    []string{"typeface", "grid", "logo", "layout", "colour scheme", "printed proof", "signage", "icon set", "letterform", "spread"},
		tool:    []string{"pencil", "printer", "set of proofs", "colour swatch book", "cutting mat"},
		verb:    []string{"design|designing|designed", "set|setting|set", "proof|proofing|proofed", "print|printing|printed", "sketch|sketching|sketched"},
		place:   []string{"studio", "print shop", "client's office", "library"},
		service: []string{"visual identity", "annual report", "exhibition catalogue", "wayfinding signs", "menu design", "book design"},
		client:  []string{"a bakery", "a local theatre", "a law firm", "a gallery", "a cycling club", "a bookshop", "a city festival"}},
}

var bizSubjects = []subject{
	{name: "bakery",
		site:    []string{"Bakery", "Bakehouse", "Bread & Co", "Corner Bakery", "Oven", "Flour & Salt"},
		about:   []string{"We are a small neighbourhood bakery making bread, buns and cakes every morning.", "We bake by hand in small batches, starting well before the shop opens."},
		noun:    []string{"sourdough loaf", "rye bread", "cinnamon bun", "seasonal cake", "morning batch", "pastry", "baguette", "seed loaf"},
		tool:    []string{"deck oven", "mixer", "proving cabinet"},
		verb:    []string{"bake|baking|baked", "deliver|delivering|delivered", "prepare|preparing|prepared", "serve|serving|served"},
		place:   []string{"shop", "bakehouse", "market stall", "café counter"},
		service: []string{"Daily bread", "Celebration cakes", "Wholesale for cafés", "Baking classes", "Pre-orders"},
		client:  []string{"neighbours", "local cafés", "schools", "regular customers", "event organisers"}},
	{name: "bicycle repair",
		site:    []string{"Bike Workshop", "Cycle Repair", "Wheel & Chain", "Spoke Shop", "Bike Mechanics"},
		about:   []string{"We are an independent bicycle workshop repairing everything from children's bikes to touring bikes.", "We fix bikes, build wheels and help people keep riding."},
		noun:    []string{"service", "wheel build", "brake adjustment", "puncture repair", "gear tune", "chain replacement", "safety check"},
		tool:    []string{"truing stand", "work stand", "torque wrench"},
		verb:    []string{"repair|repairing|repaired", "service|servicing|serviced", "build|building|built", "adjust|adjusting|adjusted"},
		place:   []string{"workshop", "front counter", "back room", "yard"},
		service: []string{"Basic service", "Full service", "Wheel building", "Puncture repairs", "Bike fitting", "Commuter check"},
		client:  []string{"commuters", "families", "touring cyclists", "couriers", "students"}},
	{name: "bookbinding",
		site:    []string{"Bindery", "Book Repair", "Paper & Thread", "Bookbinding Studio", "Folio"},
		about:   []string{"We repair and bind books by hand, from family bibles to theses.", "A small bindery doing repairs, new bindings and boxes for precious things."},
		noun:    []string{"leather binding", "spine repair", "thesis binding", "slipcase", "notebook", "photo album", "endpaper"},
		tool:    []string{"book press", "sewing frame", "guillotine"},
		verb:    []string{"bind|binding|bound", "repair|repairing|repaired", "sew|sewing|sewed", "restore|restoring|restored"},
		place:   []string{"bindery", "studio", "workbench"},
		service: []string{"Book repair", "Thesis binding", "Custom notebooks", "Boxes and slipcases", "Bookbinding workshops"},
		client:  []string{"students", "collectors", "libraries", "families", "artists"}},
	{name: "piano tuning",
		site:    []string{"Piano Service", "Tuning & Repair", "Piano Workshop", "Keys & Strings"},
		about:   []string{"We tune, regulate and repair pianos in homes, schools and concert halls.", "Piano tuning and repair, done carefully and without a rush."},
		noun:    []string{"tuning", "regulation", "string replacement", "hammer voicing", "pedal repair", "humidity check", "appraisal"},
		tool:    []string{"tuning lever", "set of mutes", "voicing tool"},
		verb:    []string{"tune|tuning|tuned", "regulate|regulating|regulated", "repair|repairing|repaired", "voice|voicing|voiced"},
		place:   []string{"workshop", "school hall", "living room", "concert hall"},
		service: []string{"Tuning", "Regulation", "Repairs", "Appraisals", "Moving advice"},
		client:  []string{"families", "schools", "churches", "music teachers", "concert venues"}},
	{name: "picture framing",
		site:    []string{"Frame Shop", "Framing Studio", "Mount & Frame", "Gallery Framing"},
		about:   []string{"We frame prints, paintings and objects, with a choice of mouldings cut to measure.", "A framing workshop for artists, collectors and anyone with something worth hanging."},
		noun:    []string{"oak frame", "mount board", "box frame", "conservation glass", "canvas stretch", "hanging fixture"},
		tool:    []string{"mitre saw", "mount cutter", "underpinner"},
		verb:    []string{"frame|framing|framed", "cut|cutting|cut", "mount|mounting|mounted", "hang|hanging|hung"},
		place:   []string{"workshop", "gallery", "shop", "studio"},
		service: []string{"Bespoke framing", "Box frames", "Canvas stretching", "Hanging service", "Framing for artists"},
		client:  []string{"artists", "collectors", "galleries", "offices", "families"}},
}

// docsProjects are invented tools for documentation sites.
type docsProject struct {
	what    string // "renames photos by the date they were taken"
	objects string // "photos"
	object  string // "photo"
	input   string // "a folder of photos"
}

var docsProjects = []docsProject{
	{"renames photos by the date they were taken", "photos", "photo", "a folder of photos"},
	{"turns a folder of Markdown notes into a small static website", "notes", "note", "a folder of notes"},
	{"backs up a home directory to an external disk with daily snapshots", "snapshots", "snapshot", "a home directory"},
	{"converts recipes written in plain text into printable cards", "recipes", "recipe", "a text file of recipes"},
	{"keeps a plain-text log of the hours spent on each project", "entries", "entry", "a log file"},
	{"checks a website for broken links", "links", "link", "a list of pages"},
	{"resizes and compresses images for the web", "images", "image", "a directory of images"},
	{"syncs a calendar file between two computers", "events", "event", "a calendar file"},
	{"shows the weather forecast in the terminal", "forecasts", "forecast", "a place name"},
	{"tracks household expenses in a CSV file", "expenses", "expense", "a CSV file"},
	{"generates invoices from a simple text template", "invoices", "invoice", "a template"},
	{"finds duplicate files in a directory tree", "duplicates", "duplicate", "a directory tree"},
}

var (
	toolPre  = []string{"Bram", "Tal", "Quil", "Fen", "Mor", "Cal", "Wren", "Dov", "Lum", "Pip", "Sor", "Ten", "Vel", "Hask", "Orin", "Mab", "Kest", "Bril", "Nim", "Tarn", "Sedge", "Holm"}
	toolPost = []string{"ble", "dex", "mark", "let", "wick", "stone", "line", "kit", "sum", "nest", "grain", "hop", "loom", "path", "fold", "ward"}

	firstNames = []string{"Anna", "Ben", "Clara", "Daniel", "Eva", "Felix", "Grace", "Hugo", "Iris", "Jonas", "Kate", "Leo", "Maya", "Noah", "Olivia", "Paul", "Rosa", "Sam", "Tara", "Victor", "Wendy", "Alex", "Beth", "Chris", "Dora", "Emil", "Frida", "Gus", "Hannah", "Ivan", "Julia", "Karl", "Lena", "Martin", "Nina", "Oscar", "Pia", "Ruth", "Simon", "Tom", "Ursula", "Vera", "Will", "Zoe", "Mira", "Theo", "Elsa", "Arlo", "Nell", "Rufus"}

	adjectives = []string{"small", "old", "cheap", "simple", "heavy", "light", "careful", "slow", "patient", "quiet", "stubborn", "reliable", "second-hand", "homemade", "borrowed", "oversized", "tidy", "forgiving", "new", "fiddly", "sturdy", "modest", "unusual", "familiar", "awkward", "handy"}
	seasons    = []string{"spring", "summer", "autumn", "winter"}
	timespans  = []string{"a couple of weeks", "most of the month", "three weekends", "a few evenings", "two months", "a long weekend", "the last few weeks", "half a year", "most of the summer", "one wet week"}
	months     = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	weekdays   = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
	openers    = []string{"To be honest,", "In the end,", "As usual,", "Looking back,", "For what it is worth,", "Admittedly,", "Somewhat to my surprise,", "Either way,", "On the other hand,", "Most of the time,", "Oddly enough,", "As it turned out,", "Even so,", "Before I forget,"}
	numbers    = []string{"two", "three", "four", "five", "six", "a dozen", "ten", "twenty"}
)

// First-person sentences for blog posts and portfolio write-ups.
var blogSentences = []string{
	"The {adj} {noun} took longer than I expected, mostly because of the {noun}.",
	"After {timespan} of {verbing}, the difference is easy to see.",
	"If you only change one thing, make it the {noun}.",
	"I keep a notebook next to the {tool} for exactly this reason.",
	"Nothing here is new, but writing it down helps me remember it next {season}.",
	"{season} is usually when I {verb} the {noun}, and this year was no exception.",
	"{opener} the {tool} did most of the work.",
	"My first attempt went badly: I {verbed} the {noun} far too early.",
	"{friend} suggested a {adj} {tool}, and I should have listened sooner.",
	"There is a lot of advice about the {noun}, and most of it contradicts the rest.",
	"I spent {timespan} {verbing} before I noticed the real problem was the {noun}.",
	"{opener} a {adj} {tool} is better than a clever one.",
	"The {noun} in the {place} is still the part I am least happy with.",
	"It sounds obvious, but measuring first saved me {numbers} hours.",
	"On {weekday} I {verbed} the {noun} again, this time with more patience.",
	"I have tried {numbers} different ways of {verbing} the {noun} so far.",
	"The {adj} way turned out to be the right one, which is often the case.",
	"By {month} the {noun} looked much better than it had any right to.",
	"Next time I will start with the {noun} and leave the {noun} for later.",
	"{opener} nobody else would notice the difference.",
	"A {adj} {noun} is forgiving; a {adj} {noun} is not.",
	"I wrote the steps down as I went, so the list below is close to what I actually did.",
	"{friend} came round on {weekday} and spotted the mistake in about a minute.",
	"The {tool} lives in the {place} now, where I can actually find it.",
	"What helped most was slowing down and {verbing} one thing at a time.",
	"I am still not sure the {noun} was worth the effort, but I enjoyed it.",
	"Every guide says to {verb} the {noun} first; I now understand why.",
	"The weather did not help, and the {place} was cold most of the time.",
	"{opener} the result is good enough, and good enough is the goal.",
	"I have since bought a second {tool}, which says something.",
	"Half of the job was {verbing}, the other half was cleaning up afterwards.",
	"The {noun} is the one detail I would change if I started again.",
	"This post is mostly a note to myself, but perhaps it helps someone else.",
	"I did not expect the {noun} to matter as much as it did.",
	"It took {numbers} tries and one {adj} {tool} to get it right.",
	"{opener} I enjoy this part more than the finished result.",
}

// "We" sentences for small business pages.
var bizSentences = []string{
	"We have been looking after {client} for many years and still enjoy it.",
	"Every {noun} is done in our {place} by someone who has done it many times before.",
	"If you are not sure what you need, come in and ask; we are happy to explain.",
	"We keep prices simple and tell you the cost before we start.",
	"Most jobs are ready within a week, sometimes sooner.",
	"We use a {adj} {tool} for this, which takes a little longer but lasts.",
	"In {season} we are busier than usual, so please book ahead.",
	"{opener} we would rather do a few things well than many things quickly.",
	"Many of our {client} found us by word of mouth, which we take as a compliment.",
	"We also offer {service} for {client}; just ask at the counter.",
	"The {place} is open to visitors, and you are welcome to watch us work.",
	"We are a small team, so please be patient if we do not answer straight away.",
	"Our {noun} has changed a little over the years, but the basics stay the same.",
	"Thank you to all the {client} who keep coming back.",
	"We try to use local suppliers wherever we can.",
}

var blogTitles = []string{
	"Notes on {verbing} the {noun}", "What I learned from a {adj} {noun}", "A {season} of {verbing}", "The {tool} I keep coming back to",
	"Fixing the {noun}, again", "{verbing} in the {place}", "Small changes to how I {verb} the {noun}", "Why I stopped worrying about the {noun}",
	"A {adj} {tool}, one year later", "Three mistakes with the {noun}", "Back to basics: the {noun}", "{season} notes", "On {verbing} slowly",
	"The {noun} problem", "A better way to {verb} the {noun}", "Looking after the {tool}", "{month} in the {place}", "Learning to {verb} properly",
	"An evening with the {noun}", "Some thoughts on the {noun}",
}

var portfolioTitles = []string{"{service} for {client}", "A {adj} {service}", "{service}, {season} edition", "{service} for {client}", "The {adj} {service}"}

var bizNewsTitles = []string{"{season} opening hours", "New: {service}", "We are taking bookings for {month}", "A note on {service}", "Closed for a week in {month}", "Thank you for a busy {season}", "{service} now available on {weekday}s"}

var siteNamePatterns = []string{"{site} Notes", "The {adj} {site}", "{friend}'s {site}", "{site} Diary", "Notes from the {site}", "{site} Journal", "{adj} {site}", "{site} Log"}

func splitVerbs(vs []string) (base, ing, past []string) {
	for _, v := range vs {
		p := strings.Split(v, "|")
		base, ing, past = append(base, p[0]), append(ing, p[1]), append(past, p[2])
	}
	return
}

func (s subject) vocab() map[string][]string {
	b, i, p := splitVerbs(s.verb)
	var svc []string
	for _, x := range s.service { // "Thesis binding" in a list, "thesis binding" in a sentence
		svc = append(svc, strings.ToLower(x[:1])+x[1:])
	}
	return map[string][]string{
		"noun": s.noun, "tool": s.tool, "verb": b, "verbing": i, "verbed": p, "place": s.place,
		"site": s.site, "service": svc, "client": s.client,
		"adj": adjectives, "season": seasons, "timespan": timespans, "month": months, "weekday": weekdays,
		"opener": openers, "numbers": numbers, "friend": firstNames,
	}
}
