// ground/airport.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// Package ground holds the surface of an airport: its runways, taxiways and
// parking spots, and the network that aircraft taxi along.
package ground

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	gomath "math"
	"slices"
	"strings"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/math"
)

// Point is a position on an airport's surface: feet east and north of the
// airport's origin. Latitude and longitude in a math.Point2LL are only good
// to a couple of feet, which is too coarse on the ground.
type Point = [2]float32

// Airport is the surface of an airport. Nothing changes it once it is loaded,
// so sims may share one.
type Airport struct {
	ICAO     av.ICAOAirportCode
	Runways  []Runway
	Taxiways []Taxiway
	Spots    []Spot

	// Nodes and Edges are the network that aircraft taxi along.
	Nodes []Node
	Edges []Edge

	// The origin of the airport's Points, in degrees.
	OriginLong, OriginLat float64
}

// Runway is a strip of pavement that is a runway from both of its ends.
type Runway struct {
	Name   string // as on the map: "3 - 21"
	Ends   [2]RunwayEnd
	Points []Point // along the centerline from Ends[0] to Ends[1]
}

// RunwayEnd is where takeoffs on the runway with the given id start.
type RunwayEnd struct {
	Id      av.RunwayID
	Node    int
	Heading math.TrueHeading
}

// Taxiway is a named taxiway; its points run along its centerline.
type Taxiway struct {
	Name   string
	Points []Point
}

// Spot is a parking spot.
type Spot struct {
	Name     string
	Location Point
	// Heading is the way an aircraft on the spot faces: toward the taxiway
	// that it leaves for, unless the map gives a heading.
	Heading math.TrueHeading
	Node    int
}

// Node is a point of the taxi network.
type Node struct {
	Location Point
	Edges    []int // the edges that meet at the node
}

// Edge joins two nodes of the taxi network.
type Edge struct {
	Nodes  [2]int
	Way    string // the taxiway's or the runway's name; empty on the ramp
	Runway bool
	Length float32 // feet
}

// Other returns the node at the other end of the edge from n.
func (e Edge) Other(n int) int {
	if e.Nodes[0] == n {
		return e.Nodes[1]
	}
	return e.Nodes[0]
}

const feetPerDegree = 60 * 6076.12

// Path returns the path of the airport's map in the resources.
func Path(icao av.ICAOAirportCode) string {
	return "ground/" + string(icao) + ".geojson"
}

// Load reads the map of the airport from the resources. It returns an error
// if some parking spot has no way to taxi to the runways.
func Load(resources fs.FS, icao av.ICAOAirportCode) (*Airport, error) {
	contents, err := fs.ReadFile(resources, Path(icao))
	if err != nil {
		return nil, err
	}
	ap, err := Parse(icao, contents)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", Path(icao), err)
	}
	return ap, nil
}

// feature is a feature of an ATCTrainer airport map.
type feature struct {
	Geometry struct {
		Type        string
		Coordinates json.RawMessage
	}
	Properties struct {
		Type    string
		Name    string
		Heading *float32
	}
}

// Parse reads an airport's map in ATCTrainer's format.
func Parse(icao av.ICAOAirportCode, contents []byte) (*Airport, error) {
	var file struct{ Features []feature }
	if err := json.Unmarshal(contents, &file); err != nil {
		return nil, err
	}

	// The origin is the middle of the airport.
	type shape struct {
		feature
		points [][2]float64
	}
	var shapes []shape
	lo, hi := [2]float64{gomath.Inf(1), gomath.Inf(1)}, [2]float64{gomath.Inf(-1), gomath.Inf(-1)}
	for _, f := range file.Features {
		s := shape{feature: f}
		var err error
		switch f.Geometry.Type {
		case "Point":
			s.points = make([][2]float64, 1)
			err = json.Unmarshal(f.Geometry.Coordinates, &s.points[0])
		case "LineString":
			err = json.Unmarshal(f.Geometry.Coordinates, &s.points)
			if err == nil && len(s.points) < 2 {
				err = errors.New("a line needs two points")
			}
		default:
			err = fmt.Errorf("unexpected geometry %q", f.Geometry.Type)
		}
		if err != nil {
			return nil, fmt.Errorf("%s %q: %w", f.Properties.Type, f.Properties.Name, err)
		}
		for _, p := range s.points {
			for i := range p {
				lo[i], hi[i] = min(lo[i], p[i]), max(hi[i], p[i])
			}
		}
		shapes = append(shapes, s)
	}
	if len(shapes) == 0 {
		return nil, errors.New("the map is empty")
	}

	ap := &Airport{ICAO: icao, OriginLong: (lo[0] + hi[0]) / 2, OriginLat: (lo[1] + hi[1]) / 2}
	parkedHeadings := make(map[string]math.TrueHeading)
	for _, s := range shapes {
		var points []Point
		for _, p := range s.points {
			points = append(points, ap.fromDegrees(p[0], p[1]))
		}
		switch name := strings.TrimSpace(s.Properties.Name); s.Properties.Type {
		case "parking":
			if slices.ContainsFunc(ap.Spots, func(s Spot) bool { return s.Name == name }) {
				return nil, fmt.Errorf("parking %q is on the map twice", name)
			}
			if h := s.Properties.Heading; h != nil && *h != 0 {
				parkedHeadings[name] = math.TrueHeading(*h)
			}
			ap.Spots = append(ap.Spots, Spot{Name: name, Location: points[0]})
		case "taxiway":
			ap.Taxiways = append(ap.Taxiways, Taxiway{Name: name, Points: points})
		case "runway":
			rwy, err := makeRunway(name, points)
			if err != nil {
				return nil, err
			}
			ap.Runways = append(ap.Runways, rwy)
		default:
			return nil, fmt.Errorf("%q: unexpected type %q", name, s.Properties.Type)
		}
	}
	if len(ap.Runways) == 0 {
		return nil, errors.New("the map has no runway")
	}

	ap.makeNetwork()
	for i := range ap.Spots {
		spot := &ap.Spots[i]
		if err := ap.connectSpot(spot); err != nil {
			return nil, err
		}
		if h, ok := parkedHeadings[spot.Name]; ok {
			spot.Heading = h
		}
	}
	for _, spot := range ap.Spots {
		for _, rwy := range ap.Runways {
			for _, end := range rwy.Ends {
				if _, ok := ap.ShortestPath(spot.Node, end.Node); !ok {
					return nil, fmt.Errorf("parking %q has no taxi route to runway %s", spot.Name, end.Id)
				}
			}
		}
	}
	return ap, nil
}

func (ap *Airport) fromDegrees(long, lat float64) Point {
	return Point{
		float32((long - ap.OriginLong) * feetPerDegree * gomath.Cos(ap.OriginLat*gomath.Pi/180)),
		float32((lat - ap.OriginLat) * feetPerDegree),
	}
}

// FromLatLong returns the point on the surface at the given position.
func (ap *Airport) FromLatLong(p math.Point2LL) Point {
	return ap.fromDegrees(float64(p[0]), float64(p[1]))
}

// LatLong returns the position of a point on the surface.
func (ap *Airport) LatLong(p Point) math.Point2LL {
	return math.Point2LL{
		float32(ap.OriginLong + float64(p[0])/(feetPerDegree*gomath.Cos(ap.OriginLat*gomath.Pi/180))),
		float32(ap.OriginLat + float64(p[1])/feetPerDegree),
	}
}

// Spot returns the parking spot with the given name.
func (ap *Airport) Spot(name string) (Spot, bool) {
	i := slices.IndexFunc(ap.Spots, func(s Spot) bool { return s.Name == name })
	if i == -1 {
		return Spot{}, false
	}
	return ap.Spots[i], true
}

// ParkingSpots returns the spots where flights park. The maps also have spots
// on the taxiways next to the runways, for starting a flight there.
func (ap *Airport) ParkingSpots() []Spot {
	return slices.DeleteFunc(slices.Clone(ap.Spots), func(s Spot) bool { return strings.HasPrefix(s.Name, "RWY") })
}

// RunwayEnd returns the end that takeoffs on the given runway start from.
func (ap *Airport) RunwayEnd(id av.RunwayID) (RunwayEnd, bool) {
	for _, rwy := range ap.Runways {
		for _, end := range rwy.Ends {
			if end.Id == id.Base() {
				return end, true
			}
		}
	}
	return RunwayEnd{}, false
}

// Bounds returns the extent of the airport's pavement and parking.
func (ap *Airport) Bounds() math.Extent2D {
	e := math.EmptyExtent2D()
	for _, n := range ap.Nodes {
		e = math.Union(e, n.Location)
	}
	return e
}

// makeRunway makes the runway of the given name, which has the ids of its two
// ends in either order.
func makeRunway(name string, points []Point) (Runway, error) {
	var ids []av.RunwayID
	for _, f := range strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '-' || r == '/' }) {
		id, ok := av.ParseRunwayID(f)
		if !ok {
			return Runway{}, fmt.Errorf("runway %q: %q isn't a runway", name, f)
		}
		ids = append(ids, id)
	}
	if len(ids) != 2 {
		return Runway{}, fmt.Errorf("runway %q: its name must give both of its ends", name)
	}

	n := len(points)
	hdg := [2]math.TrueHeading{
		math.VectorHeading(math.Sub2f(points[n-1], points[0])),
		math.VectorHeading(math.Sub2f(points[0], points[n-1])),
	}
	// Runway numbers are magnetic, but the difference is nowhere near enough
	// to take one end for the other.
	number := func(id av.RunwayID) math.TrueHeading {
		var n int
		fmt.Sscanf(string(id), "%d", &n)
		return math.NormalizeHeading(math.TrueHeading(10 * n))
	}
	if math.HeadingDifference(number(ids[0]), hdg[0]) > 90 {
		ids[0], ids[1] = ids[1], ids[0]
	}
	return Runway{
		Name:   name,
		Ends:   [2]RunwayEnd{{Id: ids[0], Heading: hdg[0]}, {Id: ids[1], Heading: hdg[1]}},
		Points: points,
	}, nil
}
