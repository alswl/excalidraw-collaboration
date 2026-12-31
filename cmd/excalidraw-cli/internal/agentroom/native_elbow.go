package agentroom

import (
	"maps"
	"math"
	"slices"
)

func elbowPath(arrow Element) ([]point, error) {
	if field[float64](arrow, "angle") != 0 || field[bool](arrow, "startIsSpecial") || field[bool](arrow, "endIsSpecial") {
		return nil, failure("UNSUPPORTED_BINDING")
	}
	local := field[[][]float64](arrow, "points")
	if len(local) < 2 || len(local) > 4096 {
		return nil, failure("UNSUPPORTED_BINDING")
	}
	x, y := field[float64](arrow, "x"), field[float64](arrow, "y")
	path := make([]point, len(local))
	lastAxis := -1
	for i, p := range local {
		if len(p) != 2 || !validPosition(x+p[0], y+p[1]) {
			return nil, failure("UNSUPPORTED_BINDING")
		}
		path[i] = point{x + p[0], y + p[1]}
		if i > 0 {
			axis := elbowAxis(path[i-1], path[i])
			if axis < 0 || axis == lastAxis {
				return nil, failure("UNSUPPORTED_BINDING")
			}
			lastAxis = axis
		}
	}
	return path, nil
}

func rerouteNativeElbow(arrow, original Element, before, after map[string]Element) error {
	old, err := elbowPath(original)
	if err != nil {
		return err
	}
	last := len(old) - 1
	ends := [2]point{old[0], old[last]}
	var targets [2]Element
	var displacement [2]point
	for i, key := range []string{"startBinding", "endBinding"} {
		if !present(arrow, key) {
			continue
		}
		binding := field[Element](arrow, key)
		anchor := field[[]*float64](binding, "fixedPoint")
		targetID := field[string](binding, "elementId")
		prev, next := before[targetID], after[targetID]
		if len(anchor) != 2 || anchor[0] == nil || anchor[1] == nil ||
			!liveElement(prev) || !liveElement(next) || !nativeArrowTarget(next) ||
			field[float64](next, "width") <= 0 || field[float64](next, "height") <= 0 {
			return failure("UNSUPPORTED_BINDING")
		}
		targets[i] = next
		// A translation preserves the existing native anchor and its gap.
		displacement[i] = point{field[float64](next, "x") - field[float64](prev, "x"),
			field[float64](next, "y") - field[float64](prev, "y")}
		ends[i][0] += displacement[i][0]
		ends[i][1] += displacement[i][1]
	}
	if ends[0] == old[0] && ends[1] == old[last] {
		return nil
	}
	startAxis, endAxis := elbowAxis(old[0], old[1]), elbowAxis(old[last-1], old[last])
	startDirection := old[1][startAxis] - old[0][startAxis]
	endDirection := old[last][endAxis] - old[last-1][endAxis]
	fixed := field[[]Element](arrow, "fixedSegments")
	if present(arrow, "fixedSegments") && fixed == nil {
		return failure("UNSUPPORTED_BINDING")
	}
	if targets[0] != nil && targets[1] != nil && sameElbowPoint(displacement[0], displacement[1]) {
		delta := displacement[0]
		shifted := make([]point, len(old))
		for i, p := range old {
			shifted[i] = point{p[0] + delta[0], p[1] + delta[1]}
			if !validPosition(shifted[i][0], shifted[i][1]) {
				return failure("INVALID_POINTS")
			}
		}
		if _, ok := rebaseElbowSegments(fixed, old, old); !ok ||
			!validElbowRoute(shifted, startAxis, endAxis, startDirection, endDirection, targets) {
			return failure("UNSUPPORTED_BINDING")
		}
		arrow.set("x", field[float64](original, "x")+delta[0])
		arrow.set("y", field[float64](original, "y")+delta[1])
		return nil
	}

	if last > 1 {
		// First try sliding the two outside legs, leaving the other runs in place.
		next := slices.Clone(old)
		next[0], next[last] = ends[0], ends[1]
		next[1][1-startAxis] = ends[0][1-startAxis]
		next[last-1][1-endAxis] = ends[1][1-endAxis]
		if validElbowRoute(next, startAxis, endAxis, startDirection, endDirection, targets) {
			if updated, ok := rebaseElbowSegments(fixed, old, next); ok {
				return writeNativeElbow(arrow, next, updated)
			}
		}
	}

	// Keep the interior vertices unchanged when sliding would displace a
	// fixed run. A dogleg can join a translated endpoint to that interior.
	var next []point
	if last == 1 {
		next = elbowLeg(ends[0], ends[1], startAxis)
	} else {
		next = elbowLeg(ends[0], old[1], startAxis)
		next = append(next, old[2:last]...)
		next = append(next, elbowLeg(old[last-1], ends[1], endAxis)[1:]...)
	}
	updated, ok := rebaseElbowSegments(fixed, old, next)
	if !ok || !validElbowRoute(next, startAxis, endAxis, startDirection, endDirection, targets) {
		return failure("UNSUPPORTED_BINDING")
	}
	return writeNativeElbow(arrow, next, updated)
}

func elbowLeg(start, end point, axis int) []point {
	if start[1-axis] == end[1-axis] {
		return []point{start, end}
	}
	a, b := start, end
	a[axis] = (start[axis] + end[axis]) / 2
	b[axis] = a[axis]
	return []point{start, a, b, end}
}

func elbowAxis(a, b point) int {
	if a[1] == b[1] && a[0] != b[0] {
		return 0
	}
	if a[0] == b[0] && a[1] != b[1] {
		return 1
	}
	return -1
}

func elbowLabelCenter(arrow, label Element) (float64, float64, error) {
	path, err := elbowPath(arrow)
	if err != nil {
		return 0, 0, err
	}
	if present(label, "labelPosition") {
		ratio := field[*float64](label, "labelPosition")
		if ratio == nil || *ratio < 0 || *ratio > 1 {
			return 0, 0, failure("UNSUPPORTED_BINDING")
		}
		if *ratio == 1 {
			last := path[len(path)-1]
			return last[0], last[1], nil
		}
		total := 0.0
		segments := make([]float64, len(path)-1)
		for i := range segments {
			a, b := path[i], path[i+1]
			segments[i] = math.Hypot(b[0]-a[0], b[1]-a[1])
			total += segments[i]
		}
		distance := *ratio * total
		for i, size := range segments {
			if distance <= size {
				a, b := path[i], path[i+1]
				t := distance / size
				return a[0] + (b[0]-a[0])*t, a[1] + (b[1]-a[1])*t, nil
			}
			distance -= size
		}
		last := path[len(path)-1]
		return last[0], last[1], nil
	}
	// Native elbow labels sit at the central vertex or segment midpoint.
	middle := len(path) / 2
	p := path[middle]
	if len(path)%2 == 0 {
		q := path[middle-1]
		p = point{(p[0] + q[0]) / 2, (p[1] + q[1]) / 2}
	}
	return p[0], p[1], nil
}

func resizeElbowSegments(before, after Element, points [][]float64) error {
	path, err := elbowPath(before)
	if err != nil {
		return err
	}
	fixed := field[[]Element](before, "fixedSegments")
	segments, ok := rebaseElbowSegments(fixed, path, path)
	if fixed == nil || !ok {
		return failure("UNSUPPORTED_BINDING")
	}
	for _, segment := range segments {
		index := field[int](segment, "index")
		if elbowAxis(point(points[index-1]), point(points[index])) < 0 {
			return failure("UNSUPPORTED_BINDING")
		}
		segment.set("start", points[index-1])
		segment.set("end", points[index])
	}
	if len(segments) != 0 {
		after.set("fixedSegments", segments)
	}
	return nil
}

func validElbowRoute(path []point, startAxis, endAxis int, startDirection, endDirection float64, targets [2]Element) bool {
	last := len(path) - 1
	if len(path) > 4096 || elbowAxis(path[0], path[1]) != startAxis || elbowAxis(path[last-1], path[last]) != endAxis ||
		(path[1][startAxis]-path[0][startAxis])*startDirection <= 0 ||
		(path[last][endAxis]-path[last-1][endAxis])*endDirection <= 0 {
		return false
	}
	previous := -1
	for i := 1; i <= last; i++ {
		axis := elbowAxis(path[i-1], path[i])
		if axis < 0 || axis == previous {
			return false
		}
		previous = axis
		for j := 1; j < i-1; j++ {
			if elbowLegsIntersect(path[i-1], path[i], path[j-1], path[j]) {
				return false
			}
		}
	}
	for _, node := range targets {
		if node != nil && !frameElement(node) && elbowEntersNode(path, node) {
			return false
		}
	}
	return true
}

func elbowLegsIntersect(a, b, c, d point) bool {
	for axis := range 2 {
		if max(a[axis], b[axis]) < min(c[axis], d[axis]) || max(c[axis], d[axis]) < min(a[axis], b[axis]) {
			return false
		}
	}
	return true
}

func rebaseElbowSegments(fixed []Element, old, next []point) ([]Element, bool) {
	if len(fixed) == 0 {
		return nil, true
	}
	updated := make([]Element, 0, len(fixed))
	runs := make(map[[2]point]int, len(next)-1)
	seen := make(map[int]bool, len(fixed))
	for i := 1; i < len(next); i++ {
		runs[[2]point{next[i-1], next[i]}] = i
	}
	local := func(p, origin point) point { return point{p[0] - origin[0], p[1] - origin[1]} }
	for _, segment := range fixed {
		i := field[int](segment, "index")
		start, end := field[[]float64](segment, "start"), field[[]float64](segment, "end")
		if i < 1 || i >= len(old) || seen[i] || len(start) != 2 || len(end) != 2 ||
			!sameElbowPoint(point(start), local(old[i-1], old[0])) || !sameElbowPoint(point(end), local(old[i], old[0])) {
			return nil, false
		}
		seen[i] = true
		j := runs[[2]point{old[i-1], old[i]}]
		if j == 0 {
			return nil, false
		}
		copy := maps.Clone(segment)
		copy.set("index", j)
		copy.set("start", local(next[j-1], next[0]))
		copy.set("end", local(next[j], next[0]))
		updated = append(updated, copy)
	}
	return updated, true
}

func sameElbowPoint(a, b point) bool {
	return math.Abs(a[0]-b[0]) <= 1e-6 && math.Abs(a[1]-b[1]) <= 1e-6
}

func writeNativeElbow(arrow Element, path []point, fixed []Element) error {
	points := make([][]float64, len(path))
	for i, p := range path {
		points[i] = []float64{p[0], p[1]}
	}
	if err := setNativePath(arrow, points, 0, 0); err != nil {
		return err
	}
	if len(fixed) != 0 {
		arrow.set("fixedSegments", fixed)
	}
	return nil
}

// Check against the same normalized rectangle, diamond and ellipse outlines
// as the earlier route implementation. Tangency does not enter the outline.
func elbowEntersNode(path []point, node Element) bool {
	cx, cy := center(node)
	w, h := field[float64](node, "width")/2, field[float64](node, "height")/2
	sin, cos := math.Sincos(-field[float64](node, "angle"))
	kind := field[string](node, "type")
	project := func(p point) point {
		p = rotatePoint(p, cx, cy, sin, cos)
		x, y := (p[0]-cx)/w, (p[1]-cy)/h
		if kind == "diamond" {
			return point{x + y, x - y}
		}
		return point{x, y}
	}
	a := project(path[0])
	for _, next := range path[1:] {
		b := project(next)
		if elbowIntersectsOutline(a, b, kind == "ellipse") {
			return true
		}
		a = b
	}
	return false
}

func elbowIntersectsOutline(a, b point, ellipse bool) bool {
	const edge = 1 - 1e-6
	d := point{b[0] - a[0], b[1] - a[1]}
	if ellipse {
		length := d[0]*d[0] + d[1]*d[1]
		if length > 0 {
			t := min(1, max(0, -(a[0]*d[0]+a[1]*d[1])/length))
			a = point{a[0] + t*d[0], a[1] + t*d[1]}
		}
		return a[0]*a[0]+a[1]*a[1] < edge*edge
	}
	low, high := 0.0, 1.0
	for axis := range 2 {
		if d[axis] == 0 {
			if math.Abs(a[axis]) >= edge {
				return false
			}
			continue
		}
		start, end := (-edge-a[axis])/d[axis], (edge-a[axis])/d[axis]
		low, high = max(low, min(start, end)), min(high, max(start, end))
	}
	return low < high
}
