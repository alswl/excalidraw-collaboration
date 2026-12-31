package agentroom

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
)

type point [2]float64

type renderAsset struct {
	image image.Image
	url   string
}

type drawItem struct {
	points []point
	closed bool
	fill   color.NRGBA
	stroke color.NRGBA
	width  float64
	dash   string
	asset  *renderAsset
	source imageSource
}

// imageSource is a rectangle in normalized coordinates of the original raster.
type imageSource struct{ x, y, width, height float64 }

var fullImage = imageSource{width: 1, height: 1}

type drawing struct {
	items      []drawItem
	labels     []string
	notes      []string
	background color.NRGBA
	min, max   point
}

type ImageResult struct {
	Width  int      `json:"width"`
	Height int      `json:"height"`
	Notes  []string `json:"notes,omitempty"`
}

const maxDrawingItems = 30000

func Render(doc SeedDrawing, format string) ([]byte, ImageResult, error) {
	d, err := buildDrawing(doc)
	if err != nil {
		return nil, ImageResult{}, err
	}
	size := ImageResult{max(1, int(math.Ceil(d.max[0]-d.min[0]))), max(1, int(math.Ceil(d.max[1]-d.min[1]))), d.notes}
	if size.Width > 4096 || size.Height > 4096 || size.Width*size.Height > 4_000_000 {
		return nil, ImageResult{}, failure("LIMIT_EXCEEDED")
	}
	switch format {
	case "svg":
		return renderSVG(d, size), size, nil
	case "png":
		png, err := renderPNG(d, size)
		return png, size, err
	default:
		return nil, ImageResult{}, failure("UNSUPPORTED_PROFILE")
	}
}

func buildDrawing(doc SeedDrawing) (drawing, error) {
	elements := doc.Elements
	files := doc.Files
	app := doc.AppState
	background, err := renderColor(field[string](app, "viewBackgroundColor"), color.NRGBA{255, 255, 255, 255})
	if err != nil {
		return drawing{}, err
	}
	d := drawing{background: background}
	cache := make(map[string]*renderAsset)
	for _, element := range elements {
		if field[bool](element, "isDeleted") {
			continue
		}
		if err := d.addElement(element, files, cache); err != nil {
			return drawing{}, err
		}
		if len(d.items) > maxDrawingItems {
			return drawing{}, failure("LIMIT_EXCEEDED")
		}
	}
	if len(d.items) == 0 {
		d.max = point{1, 1}
		return d, nil
	}
	d.min = point{math.Inf(1), math.Inf(1)}
	d.max = point{math.Inf(-1), math.Inf(-1)}
	for _, item := range d.items {
		padding := item.width/2 + 8
		for _, p := range item.points {
			d.min = point{min(d.min[0], p[0]-padding), min(d.min[1], p[1]-padding)}
			d.max = point{max(d.max[0], p[0]+padding), max(d.max[1], p[1]+padding)}
		}
	}
	return d, nil
}

func (d *drawing) note(note string) {
	if !slices.Contains(d.notes, note) {
		d.notes = append(d.notes, note)
	}
}

func (d *drawing) addElement(element Element, files map[string]Element, cache map[string]*renderAsset) error {
	x, y := field[float64](element, "x"), field[float64](element, "y")
	w, h := field[float64](element, "width"), field[float64](element, "height")
	if !validPosition(x, y) || w < 0 || h < 0 || w > 1e6 || h > 1e6 {
		return failure("INVALID_INPUT")
	}
	angle := field[float64](element, "angle")
	sine, cosine := math.Sincos(angle)
	cx, cy := x+w/2, y+h/2
	typeName := field[string](element, "type")
	opacity := 100.0
	if raw := element["opacity"]; raw != nil {
		if json.Unmarshal(raw, &opacity) != nil || opacity < 0 || opacity > 100 {
			return failure("INVALID_INPUT")
		}
	}
	item, err := renderStyle(element, opacity)
	if err != nil {
		return err
	}
	if field[string](element, "frameId") != "" {
		d.note("Frame membership is preserved in the scene; exports do not clip to frame bounds.")
	}
	if item.fill.A != 0 && !slices.Contains([]string{"", "solid"}, field[string](element, "fillStyle")) {
		d.note("Pattern fills use a solid approximation.")
	}
	if field[int](element, "roughness") != 0 {
		d.note("Strokes use clean geometry instead of the browser's sketch effect.")
	}
	if raw := element["roundness"]; len(raw) != 0 && !bytes.Equal(raw, []byte("null")) {
		d.note("Rounded corners use the underlying shape geometry.")
	}
	switch typeName {
	case "rectangle", "frame", "magicframe", "image":
		item.points = rectangle(x, y, w, h)
		item.closed = true
	case "diamond":
		item.points = []point{{x + w/2, y}, {x + w, y + h/2}, {x + w/2, y + h}, {x, y + h/2}}
		item.closed = true
	case "ellipse":
		item.closed = true
		for i := range 48 {
			a := float64(i) * math.Pi / 24
			item.points = append(item.points, point{cx + w/2*math.Cos(a), cy + h/2*math.Sin(a)})
		}
	case "line", "arrow", "freedraw":
		offsets := field[[][]float64](element, "points")
		if len(offsets) < 2 || len(offsets) > 4096 || len(offsets[0]) != 2 {
			return failure("INVALID_POINTS")
		}
		low, high := point{offsets[0][0], offsets[0][1]}, point{offsets[0][0], offsets[0][1]}
		for _, p := range offsets {
			if len(p) != 2 || math.Abs(p[0]) > 2e6 || math.Abs(p[1]) > 2e6 {
				return failure("INVALID_POINTS")
			}
			low, high = point{min(low[0], p[0]), min(low[1], p[1])}, point{max(high[0], p[0]), max(high[1], p[1])}
			item.points = append(item.points, point{x + p[0], y + p[1]})
		}
		cx, cy = x+(low[0]+high[0])/2, y+(low[1]+high[1])/2
		item.fill = color.NRGBA{}
		if typeName == "freedraw" {
			d.note("Freehand paths use uniform stroke width.")
		}
	case "text":
		if err := d.addText(element, x, y, cx, cy, sine, cosine, item.stroke); err != nil {
			return err
		}
		return nil
	default:
		return failure("UNSUPPORTED_PROFILE")
	}
	for i, p := range item.points {
		item.points[i] = rotatePoint(p, cx, cy, sine, cosine)
	}
	if typeName == "image" {
		if w <= 0 || h <= 0 {
			return failure("UNSUPPORTED_PROFILE")
		}
		item.source, err = imageCrop(element)
		if err != nil {
			return err
		}
		id := field[string](element, "fileId")
		asset := cache[id]
		if asset == nil {
			if len(cache) >= 16 {
				return failure("LIMIT_EXCEEDED")
			}
			asset, err = loadAsset(files[id], id)
			if err != nil {
				return err
			}
			cache[id] = asset
		}
		flip := field[[2]int](element, "scale")
		if flip[0] < 0 {
			item.points[0], item.points[1] = item.points[1], item.points[0]
			item.points[2], item.points[3] = item.points[3], item.points[2]
		}
		if flip[1] < 0 {
			item.points[0], item.points[3] = item.points[3], item.points[0]
			item.points[1], item.points[2] = item.points[2], item.points[1]
		}
		item.asset, item.width = asset, 0
		item.fill.A = uint8(math.Round(opacity * 2.55))
	}
	d.items = append(d.items, item)
	if typeName == "arrow" || typeName == "line" {
		d.addArrowHead(item, field[string](element, "endArrowhead"), false)
		d.addArrowHead(item, field[string](element, "startArrowhead"), true)
	}
	return nil
}

func imageCrop(element Element) (imageSource, error) {
	if !present(element, "crop") {
		return fullImage, nil
	}
	var crop struct {
		X, Y                                       *float64
		Width, Height, NaturalWidth, NaturalHeight float64
	}
	if json.Unmarshal(element["crop"], &crop) != nil || crop.X == nil || crop.Y == nil || *crop.X < 0 || *crop.Y < 0 ||
		crop.Width <= 0 || crop.Height <= 0 || crop.NaturalWidth <= 0 || crop.NaturalHeight <= 0 {
		return imageSource{}, failure("UNSUPPORTED_PROFILE")
	}
	source := imageSource{*crop.X / crop.NaturalWidth, *crop.Y / crop.NaturalHeight,
		crop.Width / crop.NaturalWidth, crop.Height / crop.NaturalHeight}
	// Account for floating-point rounding when a crop reaches the image edge.
	const edge = 1 + 1e-12
	if source.x+source.width > edge || source.y+source.height > edge ||
		source.x >= 1 || source.y >= 1 || source.width <= 0 || source.height <= 0 {
		return imageSource{}, failure("UNSUPPORTED_PROFILE")
	}
	source.width = min(source.width, 1-source.x)
	source.height = min(source.height, 1-source.y)
	return source, nil
}

func rectangle(x, y, w, h float64) []point {
	return []point{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}
}

func rotatePoint(p point, cx, cy, sine, cosine float64) point {
	return point{cx + (p[0]-cx)*cosine - (p[1]-cy)*sine, cy + (p[0]-cx)*sine + (p[1]-cy)*cosine}
}

func renderColor(css string, fallback color.NRGBA) (color.NRGBA, error) {
	switch css {
	case "":
		return fallback, nil
	case "transparent":
		return color.NRGBA{}, nil
	case "black":
		return color.NRGBA{0, 0, 0, 255}, nil
	case "white":
		return color.NRGBA{255, 255, 255, 255}, nil
	}
	raw := strings.TrimPrefix(css, "#")
	if len(raw) == 3 {
		raw = string([]byte{raw[0], raw[0], raw[1], raw[1], raw[2], raw[2]})
	}
	data, err := hex.DecodeString(raw)
	if err != nil || (len(data) != 3 && len(data) != 4) {
		return color.NRGBA{}, failure("UNSUPPORTED_PROFILE")
	}
	result := color.NRGBA{data[0], data[1], data[2], 255}
	if len(data) == 4 {
		result.A = data[3]
	}
	return result, nil
}

func renderStyle(e Element, opacity float64) (drawItem, error) {
	stroke, err := renderColor(field[string](e, "strokeColor"), color.NRGBA{30, 30, 30, 255})
	if err != nil {
		return drawItem{}, err
	}
	fill, err := renderColor(field[string](e, "backgroundColor"), color.NRGBA{})
	if err != nil {
		return drawItem{}, err
	}
	width := 2.0
	if raw := e["strokeWidth"]; raw != nil && (json.Unmarshal(raw, &width) != nil || width < 0 || width > 128) {
		return drawItem{}, failure("INVALID_INPUT")
	}
	stroke.A = uint8(math.Round(float64(stroke.A) * opacity / 100))
	fill.A = uint8(math.Round(float64(fill.A) * opacity / 100))
	return drawItem{stroke: stroke, fill: fill, width: width, dash: field[string](e, "strokeStyle")}, nil
}

func (d *drawing) addArrowHead(item drawItem, kind string, start bool) {
	if kind == "" || item.stroke.A == 0 || item.width == 0 {
		return
	}
	i, step := len(item.points)-1, -1
	if start {
		i, step = 0, 1
	}
	tip := item.points[i]
	for j := i + step; j >= 0 && j < len(item.points); j += step {
		p := item.points[j]
		dx, dy := tip[0]-p[0], tip[1]-p[1]
		n := math.Hypot(dx, dy)
		if n == 0 {
			continue
		}
		if kind != "arrow" && kind != "triangle" {
			d.note("Arrow heads other than open arrows and triangles use an open-arrow approximation.")
		}
		length := min(max(8, item.width*4), n*.8)
		dx, dy = dx/n*length, dy/n*length
		left := point{tip[0] - dx + dy*0.45, tip[1] - dy - dx*0.45}
		right := point{tip[0] - dx - dy*0.45, tip[1] - dy + dx*0.45}
		head := drawItem{points: []point{left, tip, right}, stroke: item.stroke, width: item.width}
		if kind == "triangle" {
			head.closed, head.fill = true, item.stroke
		}
		d.items = append(d.items, head)
		return
	}
}

func loadAsset(record Element, id string) (*renderAsset, error) {
	if record == nil {
		return nil, failure("RESOURCE_UNAVAILABLE")
	}
	file, err := parseImageFile(record, id)
	if err != nil {
		return nil, err
	}
	raster, _, err := image.Decode(bytes.NewReader(file.data))
	if err != nil {
		return nil, failure("INVALID_IMAGE")
	}
	return &renderAsset{raster, field[string](record, "dataURL")}, nil
}
