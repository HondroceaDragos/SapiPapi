// Command genmaps procedurally generates upload-ready map ZIP archives for
// The Spice Rush game server, strictly validated against MapUploadService
// and MapNumericValidator rules.
//
// By default (-with-geo=true), each ZIP includes outline.json, zones-geo.json,
// and stores-geo.json placed inside the playable desert basin polygon so the
// Player Console / Spectator canvas renders every generated map visually.
// Pass -with-geo=false for YAML-only archives.
//
// Usage (PowerShell):
//
//	go run .\maps\genmaps\main.go
//	go run .\maps\genmaps\main.go -count 50 -outposts 40 -seed 20260501 -with-geo=true
package main

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type archetype struct {
	ID          string
	Label       string
	Description string
}

var archetypes = []archetype{
	{
		ID:          "balanced",
		Label:       "Balanced Basin",
		Description: "Balanced competition-style economy with realistic zone populations, moderate multi-zone overlap, and ~1.13x supply capacity.",
	},
	{
		ID:          "hub-heavy",
		Label:       "Contested Crossroads",
		Description: "High multi-zone overlap (~35-45% dual/triple/quad-zone hubs) creating sharp auction competition over intersection outposts.",
	},
	{
		ID:          "supply-crunch",
		Label:       "Supply Crunch",
		Description: "Tight wholesale drill capacity (~55-85% of max demand) with wide supplier price dispersion to stress queue bidding and splitting.",
	},
	{
		ID:          "skewed-zones",
		Label:       "Skewed Frontier",
		Description: "High population skew mixing 0-pop ghost traps, 1-store monopolies, overcrowded low-yield zones, and giant hubs.",
	},
	{
		ID:          "shelf-bottleneck",
		Label:       "Shelf Bottleneck",
		Description: "Large tribes paired with extreme shelf-capacity disparity (micro-kiosks vs mega-warehouses) to test shelf-clearing pricing.",
	},
	{
		ID:          "high-wholesale",
		Label:       "Cash Crunch Flats",
		Description: "Elevated wholesale prices (55-155/unit) stressing upfront contract working-capital reserves and dynamic price scaling.",
	},
}

var (
	zonePalette = []string{
		"#617dd1", "#99d161", "#61d1d1", "#d161b5", "#61d17d",
		"#d16161", "#d1b561", "#9961d1", "#5aa7d4", "#b3c957",
		"#54c99e", "#d16180", "#6d74d6", "#d48d54", "#68c761",
		"#c961c4", "#54b8d1", "#d4795c", "#8799d4", "#c4c957",
	}
	zoneAdjectives = []string{
		"Amber", "Ash", "Basalt", "Brimstone", "Bronze", "Caldera", "Cinder", "Cinnabar",
		"Cobalt", "Copper", "Crimson", "Dune", "Dust", "Ember", "Flint", "Garnet",
		"Gilded", "Glass", "Gold", "Granite", "Haze", "Iron", "Ivory", "Jade",
		"Jasper", "Mirage", "Obsidian", "Ochre", "Onyx", "Opal", "Parched", "Quartz",
		"Redrock", "Rust", "Saffron", "Salt", "Sand", "Scarlet", "Scorch", "Shale",
		"Sienna", "Silica", "Sirocco", "Solar", "Solstice", "Starfall", "Sulfur", "Sun",
		"Tamarisk", "Topaz", "Umber", "Vermilion", "Wind", "Zenith",
	}
	zoneNouns = []string{
		"Basin", "Canyon", "Cistern", "Crater", "Flats", "Hollow", "Mesa", "Oasis",
		"Pass", "Plateau", "Reach", "Refuge", "Ridge", "Sands", "Steppe", "Terrace",
		"Vale", "Verge",
	}
	storeKinds = []string{
		"Bazaar", "Booth", "Caravan Hall", "Counter", "Depot", "Dry Goods", "Exchange",
		"Market", "Outfitter", "Outpost", "Post", "Provision House", "Salt Shop",
		"Spice Vault", "Stall", "Supply House", "Trade Post", "Waystation",
	}
	supplierSuffixes = []string{
		"Caravan", "Carriers", "Collective", "Combine", "Cooperative", "Drills",
		"Extraction Co.", "Freight", "Guild", "Harvesters", "Logistics", "Pipelines",
		"Pumps", "Reserves", "Syndicate", "Traders", "Union", "Works",
	}
)

type outlineDoc struct {
	Region struct {
		Type        string        `json:"type"`
		Coordinates [][][]float64 `json:"coordinates"`
	} `json:"region"`
}

type zoneGeo struct {
	Name         string     `json:"name"`
	Population   int        `json:"population"`
	C            string     `json:"c"`
	Center       [2]float64 `json:"center"`
	RadiusMeters int        `json:"radiusMeters"`
}

type storeGeo struct {
	Name          string   `json:"name"`
	ShelfCapacity int      `json:"shelfCapacity"`
	Lng           float64  `json:"lng"`
	Lat           float64  `json:"lat"`
	Zones         []string `json:"zones"`
}

type storeDef struct {
	Name          string
	ShelfCapacity int
	ZoneIndices   []int
	Lng           float64
	Lat           float64
}

type zoneDef struct {
	Name         string
	Population   int
	Color        string
	Lng          float64
	Lat          float64
	RadiusMeters int
	StoreNames   []string
}

type supplierDef struct {
	Name            string
	PricePerUnit    int
	CapacityPerTick int
}

type generatedMap struct {
	Index       int
	Slug        string
	Name        string
	Description string
	Archetype   archetype
	Zones       []zoneDef
	Stores      []storeDef
	Suppliers   []supplierDef
}

func main() {
	count := flag.Int("count", 50, "Number of maps to generate")
	outposts := flag.Int("outposts", 40, "Exact number of outposts (stores) per map")
	seed := flag.Int64("seed", 20260501, "Deterministic RNG seed")
	outDir := flag.String("out", filepath.Join("maps", "generated"), "Output directory for generated map ZIPs and manifest.csv")
	withGeo := flag.Bool("with-geo", true, "Include outline.json, zones-geo.json, and stores-geo.json so the Player Console renders each map visually")
	outlinePath := flag.String("outline", filepath.Join("player-console", "assets", "outline.json"), "Path to base outline.json used when -with-geo=true")
	keepYAML := flag.Bool("keep-yaml", false, "Also write unzipped files alongside each .zip")
	flag.Parse()

	if *count <= 0 {
		fmt.Fprintln(os.Stderr, "error: -count must be > 0")
		os.Exit(1)
	}
	if *outposts < 2 {
		fmt.Fprintln(os.Stderr, "error: -outposts must be >= 2")
		os.Exit(1)
	}

	var outlineBytes []byte
	var basinPoly [][]float64
	if *withGeo {
		var err error
		outlineBytes, err = os.ReadFile(*outlinePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: read outline %s: %v\n", *outlinePath, err)
			os.Exit(1)
		}
		var doc outlineDoc
		if err := json.Unmarshal(outlineBytes, &doc); err != nil || len(doc.Region.Coordinates) == 0 || len(doc.Region.Coordinates[0]) < 10 {
			fmt.Fprintf(os.Stderr, "error: invalid region polygon in %s\n", *outlinePath)
			os.Exit(1)
		}
		basinPoly = doc.Region.Coordinates[0]
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "error: create output dir: %v\n", err)
		os.Exit(1)
	}

	rng := rand.New(rand.NewSource(*seed))
	globalMapNames := make(map[string]bool)
	globalZoneNames := make(map[string]bool)
	globalStoreNames := make(map[string]bool)
	globalSupplierNames := make(map[string]bool)

	schedule := buildArchetypeSchedule(*count, rng)

	manifestRows := [][]string{{
		"file", "map_name", "archetype", "with_geo", "zones", "total_pop", "min_pop", "max_pop",
		"outposts", "single_zone", "dual_zone", "triple_plus_zone", "zone_store_links",
		"suppliers", "min_price", "max_price", "avg_price", "total_supply_cap", "supply_demand_ratio",
	}}

	for i := 0; i < *count; i++ {
		arch := schedule[i]
		m := generateOneMap(i+1, *outposts, arch, basinPoly, rng)

		if err := validateMap(m, *outposts, *withGeo, basinPoly, globalMapNames, globalZoneNames, globalStoreNames, globalSupplierNames); err != nil {
			fmt.Fprintf(os.Stderr, "validation failed for map %d (%s): %v\n", i+1, m.Name, err)
			os.Exit(1)
		}

		entries := map[string][]byte{
			"map.yaml":       []byte(renderMapYAML(m)),
			"stores.yaml":    []byte(renderStoresYAML(m.Stores)),
			"zones.yaml":     []byte(renderZonesYAML(m.Zones)),
			"suppliers.yaml": []byte(renderSuppliersYAML(m.Suppliers)),
		}
		if *withGeo {
			zGeoBytes, err := renderZonesGeoJSON(m.Zones)
			if err != nil {
				fmt.Fprintf(os.Stderr, "marshal zones-geo.json: %v\n", err)
				os.Exit(1)
			}
			sGeoBytes, err := renderStoresGeoJSON(m.Zones, m.Stores)
			if err != nil {
				fmt.Fprintf(os.Stderr, "marshal stores-geo.json: %v\n", err)
				os.Exit(1)
			}
			entries["outline.json"] = outlineBytes
			entries["zones-geo.json"] = zGeoBytes
			entries["stores-geo.json"] = sGeoBytes
		}

		zipName := m.Slug + ".zip"
		zipPath := filepath.Join(*outDir, zipName)
		if err := writeMapZip(zipPath, entries); err != nil {
			fmt.Fprintf(os.Stderr, "write zip %s: %v\n", zipPath, err)
			os.Exit(1)
		}

		if *keepYAML {
			subDir := filepath.Join(*outDir, m.Slug)
			if err := os.MkdirAll(subDir, 0o755); err != nil {
				fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", subDir, err)
				os.Exit(1)
			}
			for fname, content := range entries {
				if err := os.WriteFile(filepath.Join(subDir, fname), content, 0o644); err != nil {
					fmt.Fprintf(os.Stderr, "write %s: %v\n", fname, err)
					os.Exit(1)
				}
			}
		}

		stats := computeStats(m)
		manifestRows = append(manifestRows, []string{
			zipName,
			m.Name,
			m.Archetype.ID,
			strconv.FormatBool(*withGeo),
			strconv.Itoa(len(m.Zones)),
			strconv.Itoa(stats.TotalPop),
			strconv.Itoa(stats.MinPop),
			strconv.Itoa(stats.MaxPop),
			strconv.Itoa(len(m.Stores)),
			strconv.Itoa(stats.SingleZone),
			strconv.Itoa(stats.DualZone),
			strconv.Itoa(stats.TriplePlusZone),
			strconv.Itoa(stats.TotalLinks),
			strconv.Itoa(len(m.Suppliers)),
			strconv.Itoa(stats.MinPrice),
			strconv.Itoa(stats.MaxPrice),
			fmt.Sprintf("%.2f", stats.AvgPrice),
			strconv.Itoa(stats.TotalSupplyCap),
			fmt.Sprintf("%.2f", stats.SupplyRatio),
		})
	}

	manifestPath := filepath.Join(*outDir, "manifest.csv")
	if err := writeManifestCSV(manifestPath, manifestRows); err != nil {
		fmt.Fprintf(os.Stderr, "write manifest: %v\n", err)
		os.Exit(1)
	}

	byArch := make(map[string]int)
	for _, a := range schedule {
		byArch[a.ID]++
	}
	fmt.Printf("Generated %d validated map ZIPs (%d outposts each, with-geo=%v) in %s\n", *count, *outposts, *withGeo, *outDir)
	fmt.Printf("Seed: %d | Manifest: %s\n", *seed, manifestPath)
	fmt.Println("Archetype breakdown:")
	for _, a := range archetypes {
		fmt.Printf("  %-18s : %2d maps\n", a.ID, byArch[a.ID])
	}
}

func buildArchetypeSchedule(count int, rng *rand.Rand) []archetype {
	out := make([]archetype, 0, count)
	for i := 0; i < count; i++ {
		switch {
		case i%5 == 0 || i%5 == 1:
			out = append(out, archetypes[0]) // balanced (40%)
		default:
			edgeIdx := 1 + ((i - (i/5)*2) % (len(archetypes) - 1))
			out = append(out, archetypes[edgeIdx])
		}
	}
	rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func generateOneMap(idx, numOutposts int, arch archetype, basinPoly [][]float64, rng *rand.Rand) generatedMap {
	tag := fmt.Sprintf("P%02d", idx)
	slug := fmt.Sprintf("proc-%02d-%s", idx, arch.ID)
	mapName := fmt.Sprintf("Proc %02d - %s", idx, arch.Label)

	minZones := maxInt(4, numOutposts/4)
	maxZones := maxInt(minZones+1, numOutposts/2)
	if maxZones > numOutposts {
		maxZones = numOutposts
	}
	numZones := randRange(rng, minZones, minInt(maxZones, maxInt(minZones, int(math.Round(float64(numOutposts)/2.5)))))
	if numZones > numOutposts {
		numZones = numOutposts
	}

	// 1. Place zone centers inside the playable desert basin polygon.
	centers := placeZoneCenters(numZones, basinPoly, rng)

	zones := make([]zoneDef, numZones)
	usedLocalZones := make(map[string]bool)
	colorOffset := rng.Intn(len(zonePalette))
	for z := 0; z < numZones; z++ {
		zName := uniqueLocalName(tag, zoneAdjectives, zoneNouns, usedLocalZones, rng)
		pop := sampleZonePopulation(arch.ID, z, numZones, rng)
		zones[z] = zoneDef{
			Name:         zName,
			Population:   pop,
			Color:        zonePalette[(colorOffset+z)%len(zonePalette)],
			Lng:          round5(centers[z][0]),
			Lat:          round5(centers[z][1]),
			RadiusMeters: baseRadiusForPop(pop),
		}
	}

	// 2. Generate exact numOutposts stores and link them to geographically adjacent zones.
	stores := make([]storeDef, numOutposts)
	usedLocalStores := make(map[string]bool)
	for s := 0; s < numOutposts; s++ {
		sName := uniqueLocalName(tag, zoneAdjectives, storeKinds, usedLocalStores, rng)
		stores[s] = storeDef{Name: sName}
	}

	assignStoresToZones(arch.ID, zones, stores, rng)

	// 3. Place store coordinates geometrically inside their served zone circles & basin polygon.
	if len(basinPoly) > 0 {
		placeStoreCoordinates(zones, stores, basinPoly, rng)
	}

	// 4. Compute shelfCapacity per store.
	for s := range stores {
		maxZonePop := 0
		sumZonePop := 0
		for _, zi := range stores[s].ZoneIndices {
			p := zones[zi].Population
			sumZonePop += p
			if p > maxZonePop {
				maxZonePop = p
			}
		}
		stores[s].ShelfCapacity = sampleShelfCapacity(arch.ID, maxZonePop, sumZonePop, len(stores[s].ZoneIndices), s, rng)
	}

	for z := range zones {
		zones[z].StoreNames = nil
	}
	for _, st := range stores {
		for _, zi := range st.ZoneIndices {
			zones[zi].StoreNames = append(zones[zi].StoreNames, st.Name)
		}
	}
	for z := range zones {
		sort.Strings(zones[z].StoreNames)
	}

	totalPop := 0
	for _, z := range zones {
		totalPop += z.Population
	}
	suppliers := generateSuppliers(tag, arch.ID, totalPop, numOutposts, rng)

	desc := fmt.Sprintf("Procedurally generated #%02d (%s): %d zones (pop %d), %d outposts, %d drills. %s",
		idx, arch.Label, len(zones), totalPop, len(stores), len(suppliers), arch.Description)

	return generatedMap{
		Index:       idx,
		Slug:        slug,
		Name:        mapName,
		Description: desc,
		Archetype:   arch,
		Zones:       zones,
		Stores:      stores,
		Suppliers:   suppliers,
	}
}

// placeZoneCenters distributes numZones points cleanly across the playable desert basin polygon.
func placeZoneCenters(numZones int, poly [][]float64, rng *rand.Rand) [][2]float64 {
	if len(poly) == 0 {
		pts := make([][2]float64, numZones)
		for i := 0; i < numZones; i++ {
			pts[i] = [2]float64{0.20 + float64(i%5)*0.10, 0.10 + float64(i/5)*0.08}
		}
		return pts
	}

	// Interior bounding box well inside the desert basin (lng ~0.18..0.64, lat ~0.09..0.29).
	rows := 2
	if numZones >= 10 {
		rows = 3
	}
	if numZones >= 22 {
		rows = 4
	}
	cols := int(math.Ceil(float64(numZones) / float64(rows)))

	minLng, maxLng := 0.195, 0.630
	minLat, maxLat := 0.105, 0.280
	stepLng := 0.0
	if cols > 1 {
		stepLng = (maxLng - minLng) / float64(cols-1)
	}
	stepLat := 0.0
	if rows > 1 {
		stepLat = (maxLat - minLat) / float64(rows-1)
	}

	// Build candidate hex-staggered slots strictly inside poly.
	var slots [][2]float64
	for r := 0; r < rows; r++ {
		latBase := maxLat - float64(r)*stepLat
		stagger := 0.0
		if r%2 == 1 && cols > 1 {
			stagger = stepLng * 0.22
		}
		for c := 0; c < cols; c++ {
			lngBase := minLng + float64(c)*stepLng + stagger
			if lngBase > maxLng {
				lngBase = maxLng - 0.01
			}
			// Try jittered candidate first; fall back to unjittered slot.
			best := [2]float64{lngBase, latBase}
			for tries := 0; tries < 25; tries++ {
				jlng := lngBase + (rng.Float64()-0.5)*stepLng*0.32
				jlat := latBase + (rng.Float64()-0.5)*stepLat*0.32
				if pointInPolygon(jlng, jlat, poly) {
					best = [2]float64{jlng, jlat}
					break
				}
			}
			if !pointInPolygon(best[0], best[1], poly) {
				// Pull toward basin center (0.41, 0.19) until inside polygon.
				for t := 0.1; t <= 1.0; t += 0.1 {
					clng := best[0]*(1-t) + 0.41*t
					clat := best[1]*(1-t) + 0.19*t
					if pointInPolygon(clng, clat, poly) {
						best = [2]float64{clng, clat}
						break
					}
				}
			}
			slots = append(slots, best)
		}
	}

	// Shuffle slightly so unused grid slots vary across maps, then take numZones and sort geographically.
	if len(slots) > numZones {
		rng.Shuffle(len(slots), func(i, j int) { slots[i], slots[j] = slots[j], slots[i] })
		slots = slots[:numZones]
	}
	sort.Slice(slots, func(i, j int) bool {
		if math.Abs(slots[i][1]-slots[j][1]) > 0.03 {
			return slots[i][1] > slots[j][1] // north to south
		}
		return slots[i][0] < slots[j][0] // west to east
	})
	return slots
}

func placeStoreCoordinates(zones []zoneDef, stores []storeDef, poly [][]float64, rng *rand.Rand) {
	// Track single-zone store indices per zone so we can space them evenly around the zone center.
	singlesByZone := make(map[int][]int)
	var multiIndices []int
	for s, st := range stores {
		if len(st.ZoneIndices) == 1 {
			z := st.ZoneIndices[0]
			singlesByZone[z] = append(singlesByZone[z], s)
		} else {
			multiIndices = append(multiIndices, s)
		}
	}

	// 1. Place multi-zone stores first at the centroid of their zones (with tiny jitter to avoid exact overlaps),
	//    expanding member zone radii if needed so every multi-zone store sits inside all its zones' circles.
	for _, s := range multiIndices {
		var sumLng, sumLat float64
		for _, zi := range stores[s].ZoneIndices {
			sumLng += zones[zi].Lng
			sumLat += zones[zi].Lat
		}
		n := float64(len(stores[s].ZoneIndices))
		clng := sumLng / n
		clat := sumLat / n

		lng, lat := clng, clat
		for tries := 0; tries < 20; tries++ {
			candLng := clng + (rng.Float64()-0.5)*0.008
			candLat := clat + (rng.Float64()-0.5)*0.008
			if pointInPolygon(candLng, candLat, poly) {
				lng, lat = candLng, candLat
				break
			}
		}
		if !pointInPolygon(lng, lat, poly) {
			// Fallback toward first member zone center.
			z0 := zones[stores[s].ZoneIndices[0]]
			lng, lat = z0.Lng, z0.Lat
		}
		stores[s].Lng = round5(lng)
		stores[s].Lat = round5(lat)

		for _, zi := range stores[s].ZoneIndices {
			d := distMeters(stores[s].Lng, stores[s].Lat, zones[zi].Lng, zones[zi].Lat)
			need := int(math.Ceil(d)) + 350
			if zones[zi].RadiusMeters < need {
				zones[zi].RadiusMeters = need
			}
		}
	}

	// 2. Place single-zone stores evenly around each zone's interior, staying strictly inside both
	//    their own zone circle and the basin polygon.
	for zi, sList := range singlesByZone {
		z := zones[zi]
		rDeg := float64(z.RadiusMeters) / 111320.0
		baseAngle := rng.Float64() * 2 * math.Pi
		for k, s := range sList {
			angle := baseAngle + float64(k)*(2*math.Pi/float64(maxInt(1, len(sList)))) + (rng.Float64()-0.5)*0.25
			distFrac := 0.32 + rng.Float64()*0.30
			if len(sList) == 1 {
				distFrac = 0.12
			}
			lng := z.Lng + math.Cos(angle)*rDeg*distFrac
			lat := z.Lat + math.Sin(angle)*rDeg*distFrac
			if !pointInPolygon(lng, lat, poly) {
				// Shrink inward toward zone center until inside polygon.
				for scale := distFrac * 0.7; scale >= 0; scale -= 0.1 {
					candLng := z.Lng + math.Cos(angle)*rDeg*scale
					candLat := z.Lat + math.Sin(angle)*rDeg*scale
					if pointInPolygon(candLng, candLat, poly) {
						lng, lat = candLng, candLat
						break
					}
				}
			}
			if !pointInPolygon(lng, lat, poly) {
				lng, lat = z.Lng, z.Lat
			}
			stores[s].Lng = round5(lng)
			stores[s].Lat = round5(lat)
		}
	}
}

func baseRadiusForPop(pop int) int {
	// Visually pleasing radii matching Default's aesthetic (~4600m..6100m).
	r := int(math.Round(4500.0 + float64(minInt(pop, 600))*2.5))
	if r < 4500 {
		r = 4500
	}
	return r
}

func sampleZonePopulation(archID string, z, numZones int, rng *rand.Rand) int {
	switch archID {
	case "skewed-zones":
		if z == 0 {
			return 0
		}
		if z == 1 || (numZones >= 12 && z == 2) {
			return round10(randRange(rng, 650, 900))
		}
		return round10(randRange(rng, 120, 440))
	case "shelf-bottleneck":
		return round10(randRange(rng, 650, 1300))
	case "supply-crunch":
		return round10(randRange(rng, 280, 520))
	case "high-wholesale":
		return round10(randRange(rng, 220, 440))
	case "hub-heavy":
		return round10(randRange(rng, 240, 480))
	default:
		return round10(randRange(rng, 210, 470))
	}
}

func assignStoresToZones(archID string, zones []zoneDef, stores []storeDef, rng *rand.Rand) {
	numZones := len(zones)
	numStores := len(stores)

	// Precompute nearest geographic neighbors for every zone so multi-zone hubs link adjacent circles!
	neighbors := make([][]int, numZones)
	for i := 0; i < numZones; i++ {
		type pair struct {
			idx  int
			dist float64
		}
		list := make([]pair, 0, numZones-1)
		for j := 0; j < numZones; j++ {
			if i == j {
				continue
			}
			list = append(list, pair{j, distMeters(zones[i].Lng, zones[i].Lat, zones[j].Lng, zones[j].Lat)})
		}
		sort.Slice(list, func(a, b int) bool { return list[a].dist < list[b].dist })
		for _, p := range list {
			neighbors[i] = append(neighbors[i], p.idx)
		}
	}

	monopolyZone := map[int]bool{}
	crowdedZone := -1
	if archID == "skewed-zones" && numZones >= 6 {
		monopolyZone[1] = true
		crowdedZone = numZones - 1
	}

	// Step A: Guarantee every zone receives at least 1 primary store.
	storeCursor := 0
	for z := 0; z < numZones && storeCursor < numStores; z++ {
		stores[storeCursor].ZoneIndices = []int{z}
		storeCursor++
	}

	// Step B: Distribute remaining primary stores across non-monopoly zones.
	eligibleZones := make([]int, 0, numZones)
	for z := 0; z < numZones; z++ {
		if !monopolyZone[z] {
			eligibleZones = append(eligibleZones, z)
		}
	}
	if len(eligibleZones) == 0 {
		eligibleZones = []int{0}
	}

	if archID == "skewed-zones" {
		if storeCursor < numStores {
			stores[storeCursor].ZoneIndices = []int{0}
			storeCursor++
		}
		for k := 0; k < 5 && storeCursor < numStores && crowdedZone >= 0; k++ {
			stores[storeCursor].ZoneIndices = []int{crowdedZone}
			storeCursor++
		}
	}

	for storeCursor < numStores {
		z := eligibleZones[(storeCursor+rng.Intn(len(eligibleZones)))%len(eligibleZones)]
		if archID == "skewed-zones" && z == 0 && len(eligibleZones) > 1 {
			z = eligibleZones[1+rng.Intn(len(eligibleZones)-1)]
		}
		stores[storeCursor].ZoneIndices = []int{z}
		storeCursor++
	}

	// Step C: Add multi-zone overlaps using nearest geographic neighbors so circles overlap cleanly!
	dualProb := 0.22
	tripleProb := 0.04
	quadProb := 0.0
	switch archID {
	case "hub-heavy":
		dualProb = 0.34
		tripleProb = 0.12
		quadProb = 0.04
	case "skewed-zones":
		dualProb = 0.18
		tripleProb = 0.06
		quadProb = 0.03
	case "shelf-bottleneck":
		dualProb = 0.15
		tripleProb = 0.03
	}

	for s := range stores {
		baseZone := stores[s].ZoneIndices[0]
		if monopolyZone[baseZone] || (archID == "skewed-zones" && baseZone == 0) {
			continue
		}

		r := rng.Float64()
		extraZones := 0
		if r < quadProb && numZones >= 5 {
			extraZones = 3
		} else if r < quadProb+tripleProb && numZones >= 4 {
			extraZones = 2
		} else if r < quadProb+tripleProb+dualProb && numZones >= 3 {
			extraZones = 1
		}

		if extraZones == 0 {
			continue
		}

		// Pick from the 4 closest geographic neighbors so zone circles stay compact and realistic.
		poolLimit := minInt(len(neighbors[baseZone]), extraZones+2)
		var cands []int
		for _, nb := range neighbors[baseZone][:poolLimit] {
			if monopolyZone[nb] || (archID == "skewed-zones" && nb == 0) {
				continue
			}
			cands = append(cands, nb)
		}
		rng.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
		for _, nb := range cands {
			if len(stores[s].ZoneIndices) >= 1+extraZones {
				break
			}
			if !containsInt(stores[s].ZoneIndices, nb) {
				stores[s].ZoneIndices = append(stores[s].ZoneIndices, nb)
			}
		}
		sort.Ints(stores[s].ZoneIndices)
	}
}

func sampleShelfCapacity(archID string, maxZonePop, sumZonePop, zoneCount, storeIdx int, rng *rand.Rand) int {
	switch archID {
	case "shelf-bottleneck":
		switch storeIdx % 3 {
		case 0:
			return round10(randRange(rng, 40, 110))
		case 1:
			return round10(randRange(rng, 200, 360))
		default:
			return round10(randRange(rng, 750, 1200))
		}
	case "skewed-zones":
		if maxZonePop == 0 {
			return round10(randRange(rng, 420, 540))
		}
		if zoneCount >= 3 {
			if storeIdx%2 == 0 {
				return round10(randRange(rng, 220, 320))
			}
			return round10(minInt(1100, int(float64(sumZonePop)*0.55)))
		}
	}

	base := float64(maxZonePop)
	if base < 180 {
		base = 200
	}
	if zoneCount >= 3 {
		base *= 1.15
	} else if zoneCount == 2 {
		base *= 1.05
	}
	jitter := 0.90 + rng.Float64()*0.20
	capVal := round10(int(math.Round(base * jitter)))
	if capVal < 40 {
		capVal = 40
	}
	return capVal
}

func generateSuppliers(tag, archID string, totalPop, numOutposts int, rng *rand.Rand) []supplierDef {
	if totalPop < 500 {
		totalPop = 500
	}
	maxDemand := float64(totalPop) * 1.66

	var count int
	var minPrice, maxPrice int
	var capMultiplier float64

	switch archID {
	case "supply-crunch":
		count = randRange(rng, 6, 9)
		minPrice = randRange(rng, 10, 14)
		maxPrice = randRange(rng, 38, 52)
		capMultiplier = 0.50 + rng.Float64()*0.30
	case "high-wholesale":
		count = randRange(rng, 8, 12)
		minPrice = randRange(rng, 55, 110)
		maxPrice = minPrice + randRange(rng, 20, 45)
		capMultiplier = 1.05 + rng.Float64()*0.20
	case "shelf-bottleneck":
		count = randRange(rng, 10, 14)
		minPrice = randRange(rng, 17, 20)
		maxPrice = randRange(rng, 24, 28)
		capMultiplier = 0.85 + rng.Float64()*0.25
	default:
		count = randRange(rng, maxInt(6, numOutposts/4), maxInt(8, numOutposts/3))
		minPrice = randRange(rng, 16, 19)
		maxPrice = randRange(rng, 23, 27)
		capMultiplier = 1.05 + rng.Float64()*0.22
	}

	targetTotalCap := maxDemand * capMultiplier
	prices := make([]int, count)
	for i := 0; i < count; i++ {
		if count == 1 {
			prices[i] = minPrice
		} else {
			frac := float64(i) / float64(count-1)
			p := int(math.Round(float64(minPrice) + frac*float64(maxPrice-minPrice)))
			if p < 1 {
				p = 1
			}
			prices[i] = p
		}
	}

	weightSum := 0.0
	weights := make([]float64, count)
	for i, p := range prices {
		w := float64(p) * (0.92 + rng.Float64()*0.16)
		weights[i] = w
		weightSum += w
	}

	usedNames := make(map[string]bool)
	suppliers := make([]supplierDef, count)
	for i := 0; i < count; i++ {
		name := uniqueLocalName(tag, zoneAdjectives, supplierSuffixes, usedNames, rng)
		capPerTick := int(math.Round(targetTotalCap * (weights[i] / weightSum)))
		if capPerTick < 50 {
			capPerTick = 50
		}
		suppliers[i] = supplierDef{
			Name:            name,
			PricePerUnit:    prices[i],
			CapacityPerTick: capPerTick,
		}
	}
	return suppliers
}

func validateMap(
	m generatedMap,
	expectedOutposts int,
	withGeo bool,
	basinPoly [][]float64,
	globalMapNames, globalZoneNames, globalStoreNames, globalSupplierNames map[string]bool,
) error {
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("blank map name")
	}
	if globalMapNames[m.Name] {
		return fmt.Errorf("duplicate map name %q", m.Name)
	}
	globalMapNames[m.Name] = true

	if len(m.Stores) != expectedOutposts {
		return fmt.Errorf("expected %d stores, got %d", expectedOutposts, len(m.Stores))
	}
	if len(m.Zones) == 0 || len(m.Suppliers) == 0 {
		return fmt.Errorf("missing zones or suppliers")
	}

	storeSet := make(map[string]bool, len(m.Stores))
	linkedStores := make(map[string]bool, len(m.Stores))
	for _, st := range m.Stores {
		if strings.TrimSpace(st.Name) == "" || len(st.Name) > 100 {
			return fmt.Errorf("invalid store name %q", st.Name)
		}
		if st.ShelfCapacity <= 0 {
			return fmt.Errorf("store %q has non-positive shelfCapacity %d", st.Name, st.ShelfCapacity)
		}
		if storeSet[st.Name] || globalStoreNames[st.Name] {
			return fmt.Errorf("duplicate store name %q", st.Name)
		}
		if withGeo && !pointInPolygon(st.Lng, st.Lat, basinPoly) {
			return fmt.Errorf("store %q (%.5f, %.5f) outside playable basin", st.Name, st.Lng, st.Lat)
		}
		storeSet[st.Name] = true
		globalStoreNames[st.Name] = true
	}

	zoneSet := make(map[string]bool, len(m.Zones))
	for _, z := range m.Zones {
		if strings.TrimSpace(z.Name) == "" || len(z.Name) > 100 {
			return fmt.Errorf("invalid zone name %q", z.Name)
		}
		if z.Population < 0 {
			return fmt.Errorf("zone %q has negative population %d", z.Name, z.Population)
		}
		if zoneSet[z.Name] || globalZoneNames[z.Name] {
			return fmt.Errorf("duplicate zone name %q", z.Name)
		}
		if withGeo && !pointInPolygon(z.Lng, z.Lat, basinPoly) {
			return fmt.Errorf("zone %q (%.5f, %.5f) outside playable basin", z.Name, z.Lng, z.Lat)
		}
		zoneSet[z.Name] = true
		globalZoneNames[z.Name] = true
		if len(z.StoreNames) == 0 {
			return fmt.Errorf("zone %q has 0 stores", z.Name)
		}
		seenInZone := make(map[string]bool, len(z.StoreNames))
		for _, sn := range z.StoreNames {
			if !storeSet[sn] {
				return fmt.Errorf("zone %q references unknown store %q", z.Name, sn)
			}
			if seenInZone[sn] {
				return fmt.Errorf("zone %q contains duplicate store %q", z.Name, sn)
			}
			seenInZone[sn] = true
			linkedStores[sn] = true
		}
	}

	if len(linkedStores) != len(m.Stores) {
		return fmt.Errorf("unlinked stores detected: linked=%d total=%d", len(linkedStores), len(m.Stores))
	}

	supSet := make(map[string]bool, len(m.Suppliers))
	for _, sup := range m.Suppliers {
		if strings.TrimSpace(sup.Name) == "" || len(sup.Name) > 100 {
			return fmt.Errorf("invalid supplier name %q", sup.Name)
		}
		if sup.PricePerUnit <= 0 || sup.CapacityPerTick <= 0 {
			return fmt.Errorf("supplier %q has non-positive price/capacity", sup.Name)
		}
		if supSet[sup.Name] || globalSupplierNames[sup.Name] {
			return fmt.Errorf("duplicate supplier name %q", sup.Name)
		}
		supSet[sup.Name] = true
		globalSupplierNames[sup.Name] = true
	}

	return nil
}

type mapStats struct {
	TotalPop       int
	MinPop         int
	MaxPop         int
	SingleZone     int
	DualZone       int
	TriplePlusZone int
	TotalLinks     int
	MinPrice       int
	MaxPrice       int
	AvgPrice       float64
	TotalSupplyCap int
	SupplyRatio    float64
}

func computeStats(m generatedMap) mapStats {
	var st mapStats
	for i, z := range m.Zones {
		st.TotalPop += z.Population
		if i == 0 || z.Population < st.MinPop {
			st.MinPop = z.Population
		}
		if i == 0 || z.Population > st.MaxPop {
			st.MaxPop = z.Population
		}
		st.TotalLinks += len(z.StoreNames)
	}
	for _, s := range m.Stores {
		switch {
		case len(s.ZoneIndices) == 1:
			st.SingleZone++
		case len(s.ZoneIndices) == 2:
			st.DualZone++
		default:
			st.TriplePlusZone++
		}
	}
	priceSum := 0
	for i, sup := range m.Suppliers {
		priceSum += sup.PricePerUnit
		st.TotalSupplyCap += sup.CapacityPerTick
		if i == 0 || sup.PricePerUnit < st.MinPrice {
			st.MinPrice = sup.PricePerUnit
		}
		if i == 0 || sup.PricePerUnit > st.MaxPrice {
			st.MaxPrice = sup.PricePerUnit
		}
	}
	if len(m.Suppliers) > 0 {
		st.AvgPrice = float64(priceSum) / float64(len(m.Suppliers))
	}
	if st.TotalPop > 0 {
		st.SupplyRatio = float64(st.TotalSupplyCap) / (float64(st.TotalPop) * 1.66)
	}
	return st
}

func renderMapYAML(m generatedMap) string {
	return fmt.Sprintf("name: %s\ndescription: %s\n", m.Name, m.Description)
}

func renderStoresYAML(stores []storeDef) string {
	var b strings.Builder
	b.WriteString("stores:\n")
	for _, s := range stores {
		fmt.Fprintf(&b, "  - name: %s\n", s.Name)
		fmt.Fprintf(&b, "    shelfCapacity: %d\n", s.ShelfCapacity)
	}
	return b.String()
}

func renderZonesYAML(zones []zoneDef) string {
	var b strings.Builder
	b.WriteString("zones:\n")
	for _, z := range zones {
		fmt.Fprintf(&b, "  - name: %s\n", z.Name)
		fmt.Fprintf(&b, "    population: %d\n", z.Population)
		b.WriteString("    stores:\n")
		for _, sn := range z.StoreNames {
			fmt.Fprintf(&b, "      - %s\n", sn)
		}
	}
	return b.String()
}

func renderSuppliersYAML(suppliers []supplierDef) string {
	var b strings.Builder
	b.WriteString("suppliers:\n")
	for _, s := range suppliers {
		fmt.Fprintf(&b, "  - name: %s\n", s.Name)
		b.WriteString("    productCategory: PRODUCE\n")
		b.WriteString("    qualityTier: STANDARD\n")
		fmt.Fprintf(&b, "    pricePerUnit: %d\n", s.PricePerUnit)
		fmt.Fprintf(&b, "    capacityPerTick: %d\n", s.CapacityPerTick)
	}
	return b.String()
}

func renderZonesGeoJSON(zones []zoneDef) ([]byte, error) {
	out := make([]zoneGeo, len(zones))
	for i, z := range zones {
		out[i] = zoneGeo{
			Name:         z.Name,
			Population:   z.Population,
			C:            z.Color,
			Center:       [2]float64{z.Lng, z.Lat},
			RadiusMeters: z.RadiusMeters,
		}
	}
	return json.MarshalIndent(out, "", "  ")
}

func renderStoresGeoJSON(zones []zoneDef, stores []storeDef) ([]byte, error) {
	out := make([]storeGeo, len(stores))
	for i, s := range stores {
		zNames := make([]string, len(s.ZoneIndices))
		for k, zi := range s.ZoneIndices {
			zNames[k] = zones[zi].Name
		}
		out[i] = storeGeo{
			Name:          s.Name,
			ShelfCapacity: s.ShelfCapacity,
			Lng:           s.Lng,
			Lat:           s.Lat,
			Zones:         zNames,
		}
	}
	return json.MarshalIndent(out, "", "  ")
}

func writeMapZip(path string, entries map[string][]byte) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	order := []string{"map.yaml", "stores.yaml", "zones.yaml", "suppliers.yaml", "outline.json", "zones-geo.json", "stores-geo.json"}
	for _, name := range order {
		body, ok := entries[name]
		if !ok {
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		if _, err := w.Write(body); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func writeManifestCSV(path string, rows [][]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.WriteAll(rows); err != nil {
		return err
	}
	return w.Error()
}

func pointInPolygon(lng, lat float64, poly [][]float64) bool {
	inside := false
	n := len(poly)
	j := n - 1
	for i := 0; i < n; i++ {
		xi, yi := poly[i][0], poly[i][1]
		xj, yj := poly[j][0], poly[j][1]
		intersect := ((yi > lat) != (yj > lat)) &&
			(lng < (xj-xi)*(lat-yi)/(yj-yi)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}

func distMeters(lng1, lat1, lng2, lat2 float64) float64 {
	dlng := (lng1 - lng2) * 111320.0
	dlat := (lat1 - lat2) * 111320.0
	return math.Hypot(dlng, dlat)
}

func round5(v float64) float64 {
	return math.Round(v*1e5) / 1e5
}

func uniqueLocalName(tag string, adjs, nouns []string, used map[string]bool, rng *rand.Rand) string {
	for tries := 0; tries < 200; tries++ {
		cand := fmt.Sprintf("%s %s %s", tag, adjs[rng.Intn(len(adjs))], nouns[rng.Intn(len(nouns))])
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
	for i := 1; ; i++ {
		cand := fmt.Sprintf("%s %s %s %d", tag, adjs[i%len(adjs)], nouns[i%len(nouns)], i)
		if !used[cand] {
			used[cand] = true
			return cand
		}
	}
}

func randRange(rng *rand.Rand, lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + rng.Intn(hi-lo+1)
}

func round10(v int) int {
	return int(math.Round(float64(v)/10.0)) * 10
}

func containsInt(slice []int, target int) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
