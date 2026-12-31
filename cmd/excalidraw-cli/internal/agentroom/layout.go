package agentroom

import (
	"maps"
	"math"
	"slices"
)

type LayoutRequest struct {
	Operation string            `json:"operation_id"`
	Drawing   string            `json:"drawing_id"`
	Arrow     string            `json:"arrow_id"`
	Label     string            `json:"label"`
	Adjust    string            `json:"adjust_label_id,omitempty"`
	Bounds    []float64         `json:"bounds,omitempty"`
	Depends   map[string]string `json:"dependencies"`
}

type layoutBox [4]float64

type LayoutCandidate struct {
	Summary CandidateSummary
	Draft   Draft
}

type LayoutSet struct {
	Candidates []LayoutCandidate
	Noop       *Draft
	Reasons    []string
	guard      *layoutGuard
}

type layoutGuard struct {
	conn, arrow, label, tail string
	regions                  []layoutBox
	obstacles                map[string]string
	dependencies             map[string]string
}

func (request LayoutRequest) Build(snapshot Snapshot, room string) (LayoutSet, []string, error) {
	var set LayoutSet
	if snapshot.State != "ready" {
		return set, nil, failure("UNSYNCED")
	}
	if !operationPattern.MatchString(request.Operation) || !operationPattern.MatchString(request.Drawing) || !validLabel(request.Label) {
		return set, nil, failure("INVALID_LAYOUT")
	}
	scene := byID(snapshot.Elements)
	if conflict := staleDependencies(scene, request.Depends); len(conflict) > 0 {
		return set, conflict, failure("CONFLICT")
	}
	arrow := scene[request.Arrow]
	if !liveElement(arrow) || request.Depends[request.Arrow] == "" || field[bool](arrow, "locked") {
		return set, []string{request.Arrow}, failure("CONFLICT")
	}
	start, end, err := straightArrow(arrow)
	if err != nil {
		return set, nil, err
	}
	if err := validateNativeScope(scene, dependencyScope(scene, scene, []Edit{{ID: request.Arrow}})); err != nil {
		return set, nil, err
	}

	labelKey := intentNativeID(room, request.Drawing, "label/"+request.Arrow)
	for _, ref := range field[[]reference](arrow, "boundElements") {
		if ref.Type == "text" {
			if labelKey == ref.ID || request.Adjust == ref.ID {
				labelKey = ref.ID
			} else {
				// An existing label may already satisfy the text intent.
				label := scene[ref.ID]
				if request.Adjust == "" && liveElement(label) && field[string](label, "text") == request.Label &&
					field[string](label, "containerId") == request.Arrow {
					draft := Draft{Operation: request.Operation, Depends: maps.Clone(request.Depends), native: true}
					draft.Depends[ref.ID] = token(label)
					set.Noop = &draft
					return set, nil, nil
				}
				return set, []string{ref.ID}, failure("LAYOUT_ADJUSTMENT_REQUIRED")
			}
			break
		}
	}
	old := scene[labelKey]
	template := newLabel(labelKey, request.Arrow, request.Label, 0, 0)
	template["groupIds"] = arrow["groupIds"]
	template["frameId"] = arrow["frameId"]
	if liveElement(old) {
		if field[string](old, "containerId") != request.Arrow {
			return set, []string{labelKey}, failure("CONFLICT")
		}
		if field[string](old, "text") == request.Label && request.Adjust == "" {
			draft := Draft{Operation: request.Operation, Depends: maps.Clone(request.Depends), native: true}
			draft.Depends[labelKey] = token(old)
			set.Noop = &draft
			return set, nil, nil
		}
		if request.Adjust != labelKey || request.Depends[labelKey] == "" || field[bool](old, "locked") {
			return set, []string{labelKey}, failure("LAYOUT_ADJUSTMENT_REQUIRED")
		}
		template = maps.Clone(old)
		template.set("text", request.Label)
		template.set("originalText", request.Label)
		template.set("width", labelWidth(request.Label, field[float64](old, "fontSize")))
	} else if old != nil || request.Adjust != "" {
		return set, []string{labelKey}, failure("CONFLICT")
	}
	bounds := layoutBox{-1e6, -1e6, 1e6, 1e6}
	if len(request.Bounds) > 0 {
		if len(request.Bounds) != 4 || !validPosition(request.Bounds[0], request.Bounds[1]) ||
			!validPosition(request.Bounds[2], request.Bounds[3]) || request.Bounds[0] >= request.Bounds[2] || request.Bounds[1] >= request.Bounds[3] {
			return set, nil, failure("INVALID_BOUNDS")
		}
		copy(bounds[:], request.Bounds)
	}
	if frame := field[string](arrow, "frameId"); frame != "" {
		target := scene[frame]
		if !liveElement(target) || !frameElement(target) {
			return set, []string{frame}, failure("CONFLICT")
		}
		limit := boundsForLayout(target)
		bounds = layoutBox{max(bounds[0], limit[0]), max(bounds[1], limit[1]), min(bounds[2], limit[2]), min(bounds[3], limit[3])}
	}
	width, height := field[float64](template, "width"), field[float64](template, "height")
	if width <= 0 || height <= 0 {
		return set, nil, failure("INVALID_LAYOUT")
	}
	sin, cos := math.Sincos(field[float64](template, "angle"))
	coverW, coverH := math.Abs(cos)*width+math.Abs(sin)*height, math.Abs(sin)*width+math.Abs(cos)*height
	type position struct {
		ratio float64
		box   layoutBox
		x, y  float64
	}
	positions := make([]position, 0, 3)
	for _, ratio := range []float64{.5, .25, .75} {
		x, y := start[0]+(end[0]-start[0])*ratio, start[1]+(end[1]-start[1])*ratio
		positions = append(positions, position{ratio, layoutBox{x - coverW/2 - 4, y - coverH/2 - 4, x + coverW/2 + 4, y + coverH/2 + 4}, x, y})
	}
	guard := &layoutGuard{conn: snapshot.Connection, arrow: request.Arrow, label: labelKey}
	if old == nil && len(snapshot.Elements) > 0 {
		guard.tail = id(snapshot.Elements[len(snapshot.Elements)-1])
	}
	for _, p := range positions {
		guard.regions = append(guard.regions, p.box)
	}
	guard.obstacles = guard.nearby(scene)
	guard.dependencies = dependencyScope(scene, scene, []Edit{{ID: request.Arrow}})
	maps.Copy(guard.dependencies, request.Depends)
	maps.Copy(guard.dependencies, guard.obstacles)
	if guard.tail != "" {
		guard.dependencies[guard.tail] = token(scene[guard.tail])
	}
	for i, p := range positions {
		if !within(p.box, bounds) {
			set.Reasons = append(set.Reasons, "outside_bounds")
			continue
		}
		blocked := false
		for key := range guard.obstacles {
			if intersects(p.box, boundsForLayout(scene[key])) {
				blocked = true
				break
			}
		}
		if blocked {
			set.Reasons = append(set.Reasons, "overlaps_element")
			continue
		}
		label := maps.Clone(template)
		label.set("x", p.x-width/2)
		label.set("y", p.y-height/2)
		label.set("labelPosition", p.ratio)
		draft := Draft{Operation: request.Operation, Depends: maps.Clone(guard.dependencies), native: true, layout: guard}
		editor := newNativeEditor(snapshot, &draft)
		if old == nil {
			refs, err := rawReferences(arrow)
			if err != nil {
				return set, nil, err
			}
			editor.change(request.Arrow).set("boundElements", append(refs, mustJSON(reference{labelKey, "text"})))
			if err := editor.add(label); err != nil {
				return set, nil, err
			}
		} else {
			editor.change(labelKey)
			editor.after[labelKey] = label
		}
		if err := editor.finish(); err != nil {
			return set, nil, err
		}
		// Validate all candidates before disclosure, including index order,
		// geometry, reciprocal bindings and affected members.
		projection := Plan{Operation: request.Operation, Depends: maps.Clone(draft.Depends)}
		if err := makeNativePlan(scene, draft, &projection); err != nil {
			set.Reasons = append(set.Reasons, "invalid_plan")
			continue
		}
		if old != nil && len(projection.Changes) == 0 {
			draft.Edits = nil
			set.Noop = &draft
			set.guard = guard
			return set, nil, nil
		}
		id := []string{"c1", "c2", "c3"}[i]
		set.Candidates = append(set.Candidates, LayoutCandidate{CandidateSummary{
			ID: id, Offset: [2]int{round(p.x - (start[0]+end[0])/2), round(p.y - (start[1]+end[1])/2)},
			LabelSize: [2]int{round(coverW), round(coverH)}, Segment: [2]int{round(end[0] - start[0]), round(end[1] - start[1])}, Placeholder: "LABEL",
		}, draft})
	}
	set.guard = guard
	return set, nil, nil
}

func (s LayoutSet) Summaries() []CandidateSummary {
	result := make([]CandidateSummary, 0, len(s.Candidates))
	for _, c := range s.Candidates {
		result = append(result, c.Summary)
	}
	return result
}

func (s LayoutSet) Choice(id string) (Draft, bool) {
	for _, c := range s.Candidates {
		if c.Summary.ID == id {
			return c.Draft, true
		}
	}
	return Draft{}, false
}

func (s LayoutSet) Conflicts(snapshot Snapshot) []string {
	if s.guard == nil {
		return nil
	}
	if snapshot.State != "ready" || snapshot.Connection != s.guard.conn {
		return []string{s.guard.arrow}
	}
	scene := byID(snapshot.Elements)
	conflicts := staleDependencies(scene, s.guard.dependencies)
	conflicts = append(conflicts, s.guard.newObstacles(scene)...)
	slices.Sort(conflicts)
	return slices.Compact(conflicts)
}

func (g *layoutGuard) newObstacles(scene map[string]Element) []string {
	var result []string
	if g == nil {
		return nil
	}
	if g.tail != "" {
		latest, index := "", ""
		for id, e := range scene {
			if order := field[string](e, "index"); order > index {
				latest, index = id, order
			}
		}
		if latest != "" && latest != g.tail {
			result = append(result, latest)
		}
	}
	for key := range g.nearby(scene) {
		if _, ok := g.obstacles[key]; !ok {
			result = append(result, key)
		}
	}
	slices.Sort(result)
	return result
}

func (g *layoutGuard) nearby(scene map[string]Element) map[string]string {
	result := make(map[string]string)
	for key, e := range scene {
		if key == g.arrow || key == g.label || !liveElement(e) || frameElement(e) {
			continue
		}
		bounds := boundsForLayout(e)
		if slices.ContainsFunc(g.regions, func(p layoutBox) bool { return intersects(p, bounds) }) {
			result[key] = token(e)
		}
	}
	return result
}

func straightArrow(e Element) ([2]float64, [2]float64, error) {
	points := field[[][]float64](e, "points")
	if field[string](e, "type") != "arrow" || field[bool](e, "elbowed") ||
		len(points) != 2 || len(points[0]) != 2 || len(points[1]) != 2 {
		return [2]float64{}, [2]float64{}, failure("UNSUPPORTED_BINDING")
	}
	x, y := field[float64](e, "x"), field[float64](e, "y")
	a, b := [2]float64{x + points[0][0], y + points[0][1]}, [2]float64{x + points[1][0], y + points[1][1]}
	if angle := field[float64](e, "angle"); angle != 0 {
		cx, cy := (a[0]+b[0])/2, (a[1]+b[1])/2
		sin, cos := math.Sincos(angle)
		a = [2]float64{cx + (a[0]-cx)*cos - (a[1]-cy)*sin, cy + (a[0]-cx)*sin + (a[1]-cy)*cos}
		b = [2]float64{2*cx - a[0], 2*cy - a[1]}
	}
	return a, b, nil
}

func arrowLabelCenter(arrow, label Element) (float64, float64, error) {
	start, end, err := straightArrow(arrow)
	if err != nil {
		return 0, 0, err
	}
	ratio := .5
	if v := field[*float64](label, "labelPosition"); v != nil {
		if *v < 0 || *v > 1 {
			return 0, 0, failure("UNSUPPORTED_BINDING")
		}
		ratio = *v
	}
	return start[0] + (end[0]-start[0])*ratio, start[1] + (end[1]-start[1])*ratio, nil
}

func boundsForLayout(e Element) layoutBox {
	x, y := field[float64](e, "x"), field[float64](e, "y")
	l, t, r, b := x, y, x+field[float64](e, "width"), y+field[float64](e, "height")
	if points := field[[][]float64](e, "points"); len(points) > 0 {
		l, t, r, b = x, y, x, y
		for _, p := range points {
			if len(p) != 2 {
				continue
			}
			l, t, r, b = min(l, x+p[0]), min(t, y+p[1]), max(r, x+p[0]), max(b, y+p[1])
		}
	}
	sin, cos := math.Sincos(field[float64](e, "angle"))
	w, h := (r-l)/2, (b-t)/2
	cx, cy := (l+r)/2, (t+b)/2
	dx, dy := math.Abs(cos)*w+math.Abs(sin)*h, math.Abs(sin)*w+math.Abs(cos)*h
	return layoutBox{cx - dx, cy - dy, cx + dx, cy + dy}
}

func intersects(a, b layoutBox) bool {
	return a[0] <= b[2] && a[2] >= b[0] && a[1] <= b[3] && a[3] >= b[1]
}
func within(a, b layoutBox) bool { return a[0] >= b[0] && a[2] <= b[2] && a[1] >= b[1] && a[3] <= b[3] }
func round(v float64) int        { return int(math.Round(v)) }
