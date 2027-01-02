// ground/route.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package ground

import (
	"container/heap"
	"slices"
	"strings"

	"github.com/mmp/vice/math"
)

// HasWay reports whether the airport has a taxiway with the name.
func (ap *Airport) HasWay(name string) bool {
	return slices.ContainsFunc(ap.Taxiways, func(t Taxiway) bool { return t.Name == name })
}

// Runway returns the runway that the end with the given id belongs to.
func (ap *Airport) Runway(end string) (*Runway, bool) {
	for i := range ap.Runways {
		for _, e := range ap.Runways[i].Ends {
			if string(e.Id) == end {
				return &ap.Runways[i], true
			}
		}
	}
	return nil, false
}

// RunwayAt returns the name of the runway that the node is on, or "".
func (ap *Airport) RunwayAt(n int) string {
	for _, e := range ap.Nodes[n].Edges {
		if ap.Edges[e].Runway {
			return ap.Edges[e].Way
		}
	}
	return ""
}

// EdgeBetween returns the edge that joins two adjacent nodes.
func (ap *Airport) EdgeBetween(a, b int) (Edge, bool) {
	for _, e := range ap.Nodes[a].Edges {
		if ap.Edges[e].Other(a) == b {
			return ap.Edges[e], true
		}
	}
	return Edge{}, false
}

// connector reports whether a taxiway is one of those that join another to a
// runway, as A6 joins A.
func connector(way, name string) bool {
	digits, ok := strings.CutPrefix(way, name)
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// TaxiRoute returns the nodes of the way from a node that follows the named
// taxiways in order and then reaches one of the nodes for which done is true.
// The ramp may be used before the first taxiway and after the last one, and the
// last taxiway's own connector (A6 for A) needs no mention. Runways may be
// crossed but not taxied along. ok is false if there is no such way.
func (ap *Airport) TaxiRoute(from int, ways []string, done func(node int) bool) (path []int, ok bool) {
	// A state is a node along with how many of the taxiways have been
	// reached. After the last one comes its connector, and then the ramp.
	n := len(ways)
	connected, ramp := n+1, n+2
	stages := n + 3
	index := func(node, stage int) int { return node*stages + stage }

	// next returns the stage after taking a taxiway at a stage.
	next := func(stage int, e Edge) (int, bool) {
		switch {
		case e.Runway:
			return 0, false
		case e.Way == "":
			if stage == 0 {
				return 0, true
			}
			return ramp, stage >= n
		case stage == ramp && n > 0:
			return 0, false
		case stage >= 1 && stage <= n && e.Way == ways[stage-1]:
			return stage, true
		case stage < n && e.Way == ways[stage]:
			return stage + 1, true
		case stage == 0 && n > 0 && connector(e.Way, ways[0]):
			return 0, true // the way to A may be a stub that is named after it
		case n > 0 && (stage == n || stage == connected) && connector(e.Way, ways[n-1]):
			return connected, true
		}
		return 0, false
	}

	distance := make(map[int]float32)
	previous := make(map[int]int)
	start := index(from, 0)
	distance[start] = 0
	queue := &nodeQueue{{node: start}}
	for queue.Len() > 0 {
		q := heap.Pop(queue).(queuedNode)
		if q.distance > distance[q.node] {
			continue
		}
		node, stage := q.node/stages, q.node%stages
		if stage >= n && done(node) {
			for s := q.node; ; s = previous[s] {
				path = append(path, s/stages)
				if s == start {
					break
				}
			}
			slices.Reverse(path)
			return path, true
		}
		for _, i := range ap.Nodes[node].Edges {
			e := ap.Edges[i]
			st, ok := next(stage, e)
			if !ok {
				continue
			}
			to, d := index(e.Other(node), st), q.distance+e.Length
			if was, ok := distance[to]; !ok || d < was {
				distance[to], previous[to] = d, q.node
				heap.Push(queue, queuedNode{node: to, distance: d})
			}
		}
	}
	return nil, false
}

// HoldShortDistance returns how far before the end of the edge from a to b
// aircraft hold short of what is at b.
func (ap *Airport) HoldShortDistance(a, b int) float32 {
	e, ok := ap.EdgeBetween(a, b)
	if !ok {
		return 0
	}
	if ap.OnRunway(b) {
		return min(holdShortDistance, e.Length*0.7)
	}
	return min(holdShortTaxiwayDistance, e.Length*0.5)
}

// holdShortTaxiwayDistance is how far in feet from a taxiway's centerline
// aircraft hold short of it.
const holdShortTaxiwayDistance = 110

// NearestNode returns the node closest to p.
func (ap *Airport) NearestNode(p Point) int {
	best := 0
	for i := range ap.Nodes {
		if math.Distance2f(p, ap.Nodes[i].Location) < math.Distance2f(p, ap.Nodes[best].Location) {
			best = i
		}
	}
	return best
}

// PathOffRunways returns the nodes of the shortest way from a node to one for
// which done is true that neither uses nor crosses a runway.
func (ap *Airport) PathOffRunways(from int, done func(node int) bool) ([]int, bool) {
	for n := range ap.Nodes {
		if done(n) {
			if ap.OnRunway(from) || ap.OnRunway(n) {
				return nil, false
			}
			return ap.ShortestPath(from, n)
		}
	}
	return nil, false
}

// RunwayNodes returns the nodes along a runway from one of its ends.
func (ap *Airport) RunwayNodes(end int) []int {
	nodes := []int{end}
	way := ap.RunwayAt(end)
	for {
		last, next := nodes[len(nodes)-1], -1
		for _, i := range ap.Nodes[last].Edges {
			if e := ap.Edges[i]; e.Runway && e.Way == way && !slices.Contains(nodes, e.Other(last)) {
				next = e.Other(last)
			}
		}
		if next == -1 {
			return nodes
		}
		nodes = append(nodes, next)
	}
}
