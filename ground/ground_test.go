// ground/ground_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package ground

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/math"
	"github.com/mmp/vice/util"
)

// TestAllMaps loads every airport map. Loading one checks that each of its
// parking spots has a taxi route to each of its runways.
func TestAllMaps(t *testing.T) {
	entries, err := fs.ReadDir(util.GetResourcesFS(), "ground")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if path.Ext(entry.Name()) != ".geojson" {
			continue
		}
		icao := av.ICAOAirportCode(strings.TrimSuffix(entry.Name(), ".geojson"))
		ap, err := Load(util.GetResourcesFS(), icao)
		if err != nil {
			t.Error(err)
			continue
		}
		for i, n := range ap.Nodes {
			for _, e := range n.Edges {
				if !slices.Contains(ap.Edges[e].Nodes[:], i) {
					t.Errorf("%s: node %d has edge %d, which doesn't have the node", icao, i, e)
				}
			}
		}

		// The last photo is the closest one and has the whole airport.
		photos, err := LoadPhotos(util.GetResourcesFS(), icao)
		if err != nil {
			t.Error(err)
		}
		for _, ph := range photos {
			if !util.ResourceExists(ph.File) {
				t.Errorf("%s: there is no photo %s", icao, ph.File)
			}
		}
		if n := len(photos); n > 0 {
			sw, ne := ap.PhotoCorners(photos[n-1])
			if b := ap.Bounds(); b.P0[0] < sw[0] || b.P0[1] < sw[1] || b.P1[0] > ne[0] || b.P1[1] > ne[1] {
				t.Errorf("%s: %s doesn't show the whole airport", icao, photos[n-1].File)
			}
		}
	}
}

func TestHXD(t *testing.T) {
	ap, err := Load(util.GetResourcesFS(), "KHXD")
	if err != nil {
		t.Fatal(err)
	}

	end3, ok3 := ap.RunwayEnd("3")
	end21, ok21 := ap.RunwayEnd("21")
	if !ok3 || !ok21 {
		t.Fatal("no runway 3/21")
	}
	// Takeoffs on runway 21 start at the northeast end and head southwest.
	p3, p21 := ap.Nodes[end3.Node].Location, ap.Nodes[end21.Node].Location
	if p21[0] < p3[0] || p21[1] < p3[1] {
		t.Errorf("runway 21 starts at %v, southwest of runway 3 at %v", p21, p3)
	}
	if math.HeadingDifference(end21.Heading, 207) > 8 {
		t.Errorf("runway 21 heads %.0f", end21.Heading)
	}
	if d := math.Distance2f(p3, p21); d < 4500 || d > 5500 {
		t.Errorf("the runway is %.0f feet long", d)
	}

	// The terminal is northwest of the runway and general aviation southeast
	// of it, so they use different taxiways.
	for spot, want := range map[string]string{"2": "F4", "GA5": "A6"} {
		s, _ := ap.Spot(spot)
		route, ok := ap.ShortestPath(s.Node, end21.Node)
		if !ok {
			t.Fatalf("%s: no route", spot)
		}
		last := route[len(route)-2:]
		i := slices.IndexFunc(ap.Edges, func(e Edge) bool {
			return slices.Contains(e.Nodes[:], last[0]) && slices.Contains(e.Nodes[:], last[1])
		})
		if ap.Edges[i].Way != want {
			t.Errorf("%s enters runway 21 at %s rather than %s", spot, ap.Edges[i].Way, want)
		}
		for _, n := range route[:len(route)-1] {
			if ap.OnRunway(n) {
				t.Errorf("%s: the route crosses the runway", spot)
			}
		}
	}

	var ways []string
	for _, l := range ap.HoldLines() {
		ways = append(ways, l.Way)
	}
	slices.Sort(ways)
	if want := "A1 A2 A3 A5 A6 F1 F2 F3 F4"; strings.Join(ways, " ") != want {
		t.Errorf("hold lines on %v, not %s", ways, want)
	}

	p := Point{1234, -567}
	if d := math.Distance2f(ap.FromLatLong(ap.LatLong(p)), p); d > 5 {
		t.Errorf("a point moves %.1f feet on the way to latitude and longitude and back", d)
	}
}

// TestNetworkJoins checks that ways join where they cross and where one ends
// on another, though the map has no point there.
func TestNetworkJoins(t *testing.T) {
	line := func(typ, name, coords string) string {
		return `{"Type":"Feature","Geometry":{"Type":"LineString","Coordinates":[` + coords +
			`]},"Properties":{"Type":"` + typ + `","Name":"` + name + `"}}`
	}
	contents := `{"Features":[` + strings.Join([]string{
		line("runway", "9 - 27", "[-80,30],[-79.98,30]"),
		line("taxiway", "A", "[-80,30.002],[-79.98,30.002]"),
		line("taxiway", "B", "[-80,30],[-80,30.004]"),
		line("taxiway", "C", "[-79.98,30],[-79.98,30.002]"),
		`{"Geometry":{"Type":"Point","Coordinates":[-79.99,30.003]},"Properties":{"Type":"parking","Name":"1"}}`,
	}, ",") + `]}`
	ap, err := Parse("KXYZ", []byte(contents))
	if err != nil {
		t.Fatal(err)
	}
	if end, _ := ap.RunwayEnd("27"); math.HeadingDifference(end.Heading, 270) > 1 {
		t.Errorf("runway 27 heads %.0f", end.Heading)
	}
	if s, _ := ap.Spot("1"); math.HeadingDifference(s.Heading, 180) > 1 {
		t.Errorf("the spot faces %.0f rather than the taxiway", s.Heading)
	}

	// Without taxiway C and with B short of the runway, there is no way there.
	cut := strings.Replace(contents, "[-80,30],[-80,30.004]", "[-80,30.001],[-80,30.004]", 1)
	cut = strings.Replace(cut, "[-79.98,30],[-79.98,30.002]", "[-79.98,30.001],[-79.98,30.002]", 1)
	if _, err := Parse("KXYZ", []byte(cut)); err == nil || !strings.Contains(err.Error(), "no taxi route") {
		t.Errorf("got %v for a parking spot that can't reach the runway", err)
	}
}

func TestTaxiRoute(t *testing.T) {
	ap, err := Load(util.GetResourcesFS(), "KHXD")
	if err != nil {
		t.Fatal(err)
	}
	runway := func(id av.RunwayID) func(int) bool {
		end, _ := ap.RunwayEnd(id)
		return func(n int) bool { return n == end.Node }
	}
	for _, c := range []struct {
		spot string
		ways []string
		to   av.RunwayID
		last string // the taxiway that leads onto the runway, or "" if there is no route
	}{
		{"3", []string{"F", "F4"}, "21", "F4"},
		{"3", []string{"F"}, "21", "F4"},
		{"3", []string{"F"}, "3", "F1"},
		{"GA3", []string{"A", "A6"}, "21", "A6"},
		{"GA3", []string{"A"}, "3", "A1"},
		{"GA1", []string{"A", "A6"}, "21", "A6"},
		{"GA3", []string{"A6"}, "21", ""},      // the ramp isn't on A6
		{"GA3", []string{"F", "F4"}, "21", ""}, // the other side of the runway
		{"GA3", []string{"A", "A3"}, "21", ""}, // not the end of it
		{"3", []string{"F", "F4", "A6", "A"}, "3", "A1"},
	} {
		spot, _ := ap.Spot(c.spot)
		path, ok := ap.TaxiRoute(spot.Node, c.ways, runway(c.to))
		last := ""
		if ok {
			e, _ := ap.EdgeBetween(path[len(path)-2], path[len(path)-1])
			last = e.Way
		}
		if last != c.last {
			t.Errorf("%s to %s via %v: %v, onto the runway from %q, expected %q", c.spot, c.to, c.ways, path, last, c.last)
		}
	}
	// To a parking spot.
	from, _ := ap.Spot("RWY21A")
	to, _ := ap.Spot("GA7")
	if _, ok := ap.TaxiRoute(from.Node, []string{"A"}, func(n int) bool { return n == to.Node }); !ok {
		t.Error("no way to GA7 via A")
	}
}
