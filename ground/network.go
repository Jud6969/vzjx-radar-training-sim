// ground/network.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package ground

import (
	"container/heap"
	"fmt"
	"slices"

	"github.com/mmp/vice/math"
)

// joinDistance is how far apart in feet two points on the map may be and
// still be the same place.
const joinDistance = 5

// makeNetwork makes the nodes and edges of the runways and taxiways. They
// join wherever they meet or cross, whether or not the map has a point there.
func (ap *Airport) makeNetwork() {
	type segment struct {
		p      [2]Point
		way    string
		runway bool
		cuts   []Point
	}
	var segs []segment
	add := func(points []Point, way string, runway bool) {
		for i := range len(points) - 1 {
			segs = append(segs, segment{p: [2]Point{points[i], points[i+1]}, way: way, runway: runway})
		}
	}
	for _, rwy := range ap.Runways {
		add(rwy.Points, rwy.Name, true)
	}
	for _, twy := range ap.Taxiways {
		add(twy.Points, twy.Name, false)
	}

	// Cut each segment wherever another one meets it.
	for i := range segs {
		for j := range segs {
			if i == j {
				continue
			}
			a, b := &segs[i], &segs[j]
			touches := false
			for _, p := range b.p {
				if math.PointSegmentDistance(p, a.p[0], a.p[1]) < joinDistance {
					a.cuts = append(a.cuts, p)
					touches = true
				}
			}
			for _, p := range a.p {
				touches = touches || math.PointSegmentDistance(p, b.p[0], b.p[1]) < joinDistance
			}
			if touches {
				continue
			}
			if p, ok := math.SegmentSegmentIntersect(a.p[0], a.p[1], b.p[0], b.p[1]); ok {
				a.cuts = append(a.cuts, p)
			}
		}
	}

	for _, s := range segs {
		points := append([]Point{s.p[0], s.p[1]}, s.cuts...)
		slices.SortStableFunc(points, func(a, b Point) int {
			da, db := math.Distance2f(a, s.p[0]), math.Distance2f(b, s.p[0])
			switch {
			case da < db:
				return -1
			case da > db:
				return 1
			}
			return 0
		})
		for i := range len(points) - 1 {
			ap.addEdge(ap.addNode(points[i]), ap.addNode(points[i+1]), s.way, s.runway)
		}
	}

	for i := range ap.Runways {
		rwy := &ap.Runways[i]
		rwy.Ends[0].Node = ap.addNode(rwy.Points[0])
		rwy.Ends[1].Node = ap.addNode(rwy.Points[len(rwy.Points)-1])
	}
}

// addNode returns the node at p, adding one if there is none.
func (ap *Airport) addNode(p Point) int {
	best, bestDistance := -1, float32(joinDistance)
	for i, n := range ap.Nodes {
		if d := math.Distance2f(p, n.Location); d < bestDistance {
			best, bestDistance = i, d
		}
	}
	if best != -1 {
		return best
	}
	ap.Nodes = append(ap.Nodes, Node{Location: p})
	return len(ap.Nodes) - 1
}

func (ap *Airport) addEdge(a, b int, way string, runway bool) {
	if a == b || slices.ContainsFunc(ap.Nodes[a].Edges, func(e int) bool {
		return ap.Edges[e].Other(a) == b && ap.Edges[e].Way == way
	}) {
		return
	}
	ap.Edges = append(ap.Edges, Edge{
		Nodes:  [2]int{a, b},
		Way:    way,
		Runway: runway,
		Length: math.Distance2f(ap.Nodes[a].Location, ap.Nodes[b].Location),
	})
	e := len(ap.Edges) - 1
	ap.Nodes[a].Edges = append(ap.Nodes[a].Edges, e)
	ap.Nodes[b].Edges = append(ap.Nodes[b].Edges, e)
}

// connectSpot joins a parking spot to the closest taxiway that it can reach
// without crossing a runway.
func (ap *Airport) connectSpot(spot *Spot) error {
	best, bestDistance := -1, float32(0)
	var bestPoint Point
	for i, e := range ap.Edges {
		if e.Runway || e.Way == "" {
			continue
		}
		a, b := ap.Nodes[e.Nodes[0]].Location, ap.Nodes[e.Nodes[1]].Location
		p := closestPointOnSegment(spot.Location, a, b)
		d := math.Distance2f(spot.Location, p)
		if best != -1 && d >= bestDistance || ap.crossesRunway(spot.Location, p) {
			continue
		}
		best, bestDistance, bestPoint = i, d, p
	}
	if best == -1 {
		return fmt.Errorf("parking %q: no taxiway near it", spot.Name)
	}

	join := ap.splitEdge(best, bestPoint)
	if bestDistance < joinDistance {
		// It is on the taxiway itself.
		spot.Node = join
		return nil
	}
	ap.Nodes = append(ap.Nodes, Node{Location: spot.Location})
	spot.Node = len(ap.Nodes) - 1
	ap.addEdge(spot.Node, join, "", false)
	spot.Heading = math.VectorHeading(math.Sub2f(ap.Nodes[join].Location, spot.Location))
	return nil
}

func (ap *Airport) crossesRunway(a, b Point) bool {
	for _, rwy := range ap.Runways {
		for i := range len(rwy.Points) - 1 {
			if _, ok := math.SegmentSegmentIntersect(a, b, rwy.Points[i], rwy.Points[i+1]); ok {
				return true
			}
		}
	}
	return false
}

// splitEdge returns the node at point p of the edge, splitting the edge there
// unless p is at one of its ends.
func (ap *Airport) splitEdge(e int, p Point) int {
	a, b := ap.Edges[e].Nodes[0], ap.Edges[e].Nodes[1]
	for _, n := range []int{a, b} {
		if math.Distance2f(p, ap.Nodes[n].Location) < joinDistance {
			return n
		}
	}

	ap.Nodes = append(ap.Nodes, Node{Location: p, Edges: []int{e}})
	n := len(ap.Nodes) - 1
	ap.Edges[e].Nodes[1] = n
	ap.Edges[e].Length = math.Distance2f(ap.Nodes[a].Location, p)
	ap.Nodes[b].Edges = slices.DeleteFunc(ap.Nodes[b].Edges, func(i int) bool { return i == e })
	ap.addEdge(n, b, ap.Edges[e].Way, ap.Edges[e].Runway)
	return n
}

func closestPointOnSegment(p, a, b Point) Point {
	v := math.Sub2f(b, a)
	l2 := math.Dot(v, v)
	if l2 == 0 {
		return a
	}
	t := math.Clamp(math.Dot(math.Sub2f(p, a), v)/l2, 0, 1)
	return math.Add2f(a, math.Scale2f(v, t))
}

// OnRunway reports whether the node is on a runway.
func (ap *Airport) OnRunway(n int) bool {
	return slices.ContainsFunc(ap.Nodes[n].Edges, func(e int) bool { return ap.Edges[e].Runway })
}

// ShortestPath returns the nodes of the shortest way to taxi between two
// nodes, starting with from and ending with to. It stays off the runways and
// doesn't cross them, except that it may start or end on one.
func (ap *Airport) ShortestPath(from, to int) ([]int, bool) {
	const unreached = -1
	distance := make([]float32, len(ap.Nodes))
	previous := make([]int, len(ap.Nodes))
	for i := range distance {
		distance[i], previous[i] = unreached, -1
	}
	distance[from] = 0
	queue := &nodeQueue{{node: from}}
	for queue.Len() > 0 {
		next := heap.Pop(queue).(queuedNode)
		if next.node == to {
			path := []int{to}
			for n := to; n != from; n = previous[n] {
				path = append(path, previous[n])
			}
			slices.Reverse(path)
			return path, true
		}
		if next.distance > distance[next.node] || next.node != from && ap.OnRunway(next.node) {
			continue
		}
		for _, e := range ap.Nodes[next.node].Edges {
			if ap.Edges[e].Runway {
				continue
			}
			n, d := ap.Edges[e].Other(next.node), next.distance+ap.Edges[e].Length
			if distance[n] == unreached || d < distance[n] {
				distance[n], previous[n] = d, next.node
				heap.Push(queue, queuedNode{node: n, distance: d})
			}
		}
	}
	return nil, false
}

type queuedNode struct {
	node     int
	distance float32
}

type nodeQueue []queuedNode

func (q nodeQueue) Len() int           { return len(q) }
func (q nodeQueue) Less(i, j int) bool { return q[i].distance < q[j].distance }
func (q nodeQueue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *nodeQueue) Push(x any)        { *q = append(*q, x.(queuedNode)) }
func (q *nodeQueue) Pop() any {
	old := *q
	x := old[len(old)-1]
	*q = old[:len(old)-1]
	return x
}

// holdShortDistance is how far in feet from a runway's centerline aircraft
// hold short of it, where the taxiway is long enough.
const holdShortDistance = 200

// HoldLine is a marking that aircraft hold short of a runway at.
type HoldLine struct {
	Runway    string
	Way       string
	Location  Point
	Direction Point // unit vector toward the runway
}

// HoldLines returns the hold lines of the taxiways that lead to a runway.
func (ap *Airport) HoldLines() []HoldLine {
	var lines []HoldLine
	for _, e := range ap.Edges {
		if e.Runway {
			continue
		}
		for i, n := range e.Nodes {
			runway := slices.IndexFunc(ap.Nodes[n].Edges, func(e int) bool { return ap.Edges[e].Runway })
			if runway == -1 {
				continue
			}
			from, at := ap.Nodes[e.Nodes[1-i]].Location, ap.Nodes[n].Location
			dir := math.Normalize2f(math.Sub2f(at, from))
			back := min(holdShortDistance, e.Length*0.7)
			lines = append(lines, HoldLine{
				Runway:    ap.Edges[ap.Nodes[n].Edges[runway]].Way,
				Way:       e.Way,
				Location:  math.Sub2f(at, math.Scale2f(dir, back)),
				Direction: dir,
			})
		}
	}
	return lines
}
