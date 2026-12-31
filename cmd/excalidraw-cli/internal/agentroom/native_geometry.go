package agentroom

import (
	"math"
)

func (e *nativeEditor) addFrameChildren(selected map[string]bool) {
	for changed := true; changed; {
		changed = false
		for _, item := range e.ordered {
			key := id(item)
			parent := field[string](item, "frameId")
			if liveElement(item) && !selected[key] && selected[parent] {
				selected[key] = true
				changed = true
			}
		}
	}
}

func (e *nativeEditor) transform(n NativeEdit, selected map[string]bool) error {
	if n.Kind == "rotate" && len(selected) == 1 {
		for key := range selected {
			item := e.before[key]
			if field[string](item, "type") == "arrow" && field[bool](item, "elbowed") {
				if n.Angle == nil || math.Abs(*n.Angle) > 2*math.Pi {
					return failure("INVALID_TARGET")
				}
				// Like the native single-selection rotation path, keep an
				// elbow orthogonal instead of applying an element angle.
				if math.Remainder(*n.Angle-field[float64](item, "angle"), 2*math.Pi) != 0 {
					return failure("INVALID_TARGET")
				}
				return nil
			}
		}
	}
	e.addFrameChildren(selected)
	e.dependentLabels(selected)
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, item := range e.ordered {
		if !selected[id(item)] {
			continue
		}
		x, y := field[float64](item, "x"), field[float64](item, "y")
		w, h := field[float64](item, "width"), field[float64](item, "height")
		x0, y0, x1, y1 = min(x0, x), min(y0, y), max(x1, x+w), max(y1, y+h)
	}
	dx, dy, sx, sy, angle := 0.0, 0.0, 1.0, 1.0, 0.0
	switch n.Kind {
	case "move":
		if n.X != nil {
			dx = *n.X - x0
		} else if n.DX != nil {
			dx = *n.DX
		}
		if n.Y != nil {
			dy = *n.Y - y0
		} else if n.DY != nil {
			dy = *n.DY
		}
		if n.X == nil && n.Y == nil && n.DX == nil && n.DY == nil {
			return failure("INVALID_TARGET")
		}
	case "resize":
		if n.Width == nil || n.Height == nil || *n.Width <= 0 || *n.Height <= 0 || x1 <= x0 || y1 <= y0 {
			return failure("INVALID_TARGET")
		}
		sx, sy = *n.Width/(x1-x0), *n.Height/(y1-y0)
	case "rotate":
		if n.Angle == nil || math.Abs(*n.Angle) > 2*math.Pi {
			return failure("INVALID_TARGET")
		}
		angle = *n.Angle
		if n.ID != "" && len(n.IDs) == 0 && n.Group == "" {
			angle -= field[float64](e.before[n.ID], "angle")
			x0, y0 = center(e.before[n.ID])
		} else {
			x0, y0 = (x0+x1)/2, (y0+y1)/2
		}
	}
	sine, cosine := math.Sincos(angle)
	touchedArrows := make(map[string]bool)
	touchedLabels := make(map[string]bool)
	for _, item := range e.ordered {
		key := id(item)
		if !selected[key] {
			continue
		}
		if parent := field[string](item, "containerId"); parent != "" {
			if !selected[parent] {
				return failure("BOUND_LABEL_SCOPE_REQUIRED")
			}
			if angle == 0 || !unboundElbow(e.before[parent]) {
				touchedLabels[key] = true
			}
			continue
		}
		if frameElement(item) && angle != 0 {
			return failure("UNSUPPORTED_FRAME_TRANSFORM")
		}
		if angle != 0 && unboundElbow(item) {
			// Native multi-selection keeps free endpoints stationary.
			// Keep the valid orthogonal route and its fixed segments.
			path, err := elbowPath(item)
			if err != nil {
				return err
			}
			if fixed := field[[]Element](item, "fixedSegments"); present(item, "fixedSegments") {
				if _, ok := rebaseElbowSegments(fixed, path, path); fixed == nil || !ok {
					return failure("UNSUPPORTED_BINDING")
				}
			}
			continue
		}
		next := e.change(key)
		x, y, w, h := field[float64](item, "x"), field[float64](item, "y"), field[float64](item, "width"), field[float64](item, "height")
		cx, cy := x+w/2, y+h/2
		if angle != 0 {
			tx, ty := cx-x0, cy-y0
			x, y = x0+tx*cosine-ty*sine-w/2, y0+tx*sine+ty*cosine-h/2
			next.set("angle", math.Mod(field[float64](item, "angle")+angle+2*math.Pi, 2*math.Pi))
		} else {
			x, y = x0+(x-x0)*sx+dx, y0+(y-y0)*sy+dy
		}
		if points := field[[][]float64](item, "points"); len(points) != 0 && (sx != 1 || sy != 1) {
			for _, p := range points {
				if len(p) != 2 {
					return failure("INVALID_POINTS")
				}
				p[0] *= sx
				p[1] *= sy
			}
			next.set("points", points)
			if field[bool](item, "elbowed") && present(item, "fixedSegments") {
				if err := resizeElbowSegments(item, next, points); err != nil {
					return err
				}
			}
		}
		setBounds(next, x, y, w*sx, h*sy)
		if field[string](item, "type") == "arrow" && (boundID(item, "startBinding") != "" || boundID(item, "endBinding") != "") {
			touchedArrows[key] = true
		}
		for _, ref := range field[[]reference](item, "boundElements") {
			if ref.Type == "arrow" {
				touchedArrows[ref.ID] = true
			}
			if ref.Type == "text" {
				touchedLabels[ref.ID] = true
			}
		}
	}
	for _, item := range e.ordered {
		key := id(item)
		if !touchedArrows[key] {
			continue
		}
		arrow := e.change(key)
		var err error
		if field[bool](arrow, "elbowed") {
			if n.Kind != "move" || selected[key] && (!selected[boundID(item, "startBinding")] || !selected[boundID(item, "endBinding")]) {
				return failure("UNSUPPORTED_BINDING")
			}
			err = rerouteNativeElbow(arrow, item, e.before, e.after)
		} else {
			err = rerouteNativeArrow(arrow, e.after)
		}
		if err != nil {
			return err
		}
		for _, ref := range field[[]reference](arrow, "boundElements") {
			if ref.Type == "text" {
				touchedLabels[ref.ID] = true
			}
		}
	}
	for _, item := range e.ordered {
		key := id(item)
		if !touchedLabels[key] {
			continue
		}
		parent := e.after[field[string](item, "containerId")]
		if err := e.placeLabel(key, parent); err != nil {
			return err
		}
	}
	return nil
}

func unboundElbow(element Element) bool {
	return field[string](element, "type") == "arrow" && field[bool](element, "elbowed") &&
		!present(element, "startBinding") && !present(element, "endBinding")
}

func rerouteNativeArrow(arrow Element, scene map[string]Element) error {
	if field[bool](arrow, "elbowed") || field[string](arrow, "type") != "arrow" {
		return failure("UNSUPPORTED_BINDING")
	}
	points := field[[][]float64](arrow, "points")
	if len(points) != 2 || len(points[0]) != 2 || len(points[1]) != 2 {
		return failure("UNSUPPORTED_BINDING")
	}
	ox, oy := field[float64](arrow, "x"), field[float64](arrow, "y")
	world := [][]float64{{ox + points[0][0], oy + points[0][1]}, {ox + points[1][0], oy + points[1][1]}}
	if angle := field[float64](arrow, "angle"); angle != 0 {
		cx, cy := (world[0][0]+world[1][0])/2, (world[0][1]+world[1][1])/2
		sin, cos := math.Sincos(angle)
		for _, p := range world {
			x, y := p[0]-cx, p[1]-cy
			p[0], p[1] = cx+x*cos-y*sin, cy+x*sin+y*cos
		}
	}
	for i, key := range []string{"startBinding", "endBinding"} {
		if !present(arrow, key) {
			continue
		}
		b := field[fixedBinding](arrow, key)
		node := scene[b.ElementID]
		if !liveElement(node) || !nativeArrowTarget(node) || b.Mode != "orbit" || b.Point[0] < 0 || b.Point[0] > 1 || b.Point[1] < 0 || b.Point[1] > 1 {
			return failure("UNSUPPORTED_BINDING")
		}
		cx, cy := center(node)
		x, y := (b.Point[0]-.5)*field[float64](node, "width"), (b.Point[1]-.5)*field[float64](node, "height")
		length := math.Hypot(x, y)
		if length == 0 {
			return failure("UNSUPPORTED_BINDING")
		}
		x, y = x+x*6/length, y+y*6/length
		sin, cos := math.Sincos(field[float64](node, "angle"))
		world[i] = []float64{cx + x*cos - y*sin, cy + x*sin + y*cos}
	}
	arrow.set("angle", 0)
	return setNativePath(arrow, world, 0, 0)
}
