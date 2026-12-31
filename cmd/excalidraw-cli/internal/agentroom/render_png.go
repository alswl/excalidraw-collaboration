package agentroom

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"slices"
)

const supersample = 2
const rasterBudget = 100_000_000

type rasterizer struct {
	img  *image.RGBA
	work int
}

func renderPNG(d drawing, size ImageResult) ([]byte, error) {
	canvas := image.NewRGBA(image.Rect(0, 0, size.Width*supersample, size.Height*supersample))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(d.background), image.Point{}, draw.Src)
	r := rasterizer{img: canvas}
	for _, item := range d.items {
		points := make([]point, len(item.points))
		for i, p := range item.points {
			points[i] = point{(p[0] - d.min[0]) * supersample, (p[1] - d.min[1]) * supersample}
		}
		switch {
		case item.asset != nil:
			if !r.paintImage(points, item.asset.image, item.source, item.fill.A) {
				return nil, failure("LIMIT_EXCEEDED")
			}
		default:
			if item.closed && item.fill.A > 0 && !r.fill(points, item.fill) {
				return nil, failure("LIMIT_EXCEEDED")
			}
			if item.stroke.A > 0 && item.width > 0 && !r.stroke(points, item) {
				return nil, failure("LIMIT_EXCEEDED")
			}
		}
	}
	output := image.NewRGBA(image.Rect(0, 0, size.Width, size.Height))
	for y := range size.Height {
		for x := range size.Width {
			off := output.PixOffset(x, y)
			p, q := canvas.PixOffset(2*x, 2*y), canvas.PixOffset(2*x, 2*y+1)
			for c := range 4 {
				sum := int(canvas.Pix[p+c]) + int(canvas.Pix[p+4+c]) + int(canvas.Pix[q+c]) + int(canvas.Pix[q+4+c])
				output.Pix[off+c] = uint8((sum + 2) / 4)
			}
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, output); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func (r *rasterizer) spend(amount int) bool {
	r.work += amount
	return r.work <= rasterBudget
}

func (r *rasterizer) fill(points []point, c color.NRGBA) bool {
	if len(points) < 3 {
		return true
	}
	minY, maxY := points[0][1], points[0][1]
	for _, p := range points[1:] {
		minY, maxY = min(minY, p[1]), max(maxY, p[1])
	}
	top, bottom := max(0, int(math.Floor(minY))), min(r.img.Bounds().Dy(), int(math.Ceil(maxY)))
	if !r.spend(max(0, bottom-top) * len(points)) {
		return false
	}
	hits := make([]float64, 0, len(points))
	for y := top; y < bottom; y++ {
		py := float64(y) + 0.5
		hits = hits[:0]
		previous := points[len(points)-1]
		for _, p := range points {
			if (p[1] > py) != (previous[1] > py) {
				hits = append(hits, p[0]+(py-p[1])*(previous[0]-p[0])/(previous[1]-p[1]))
			}
			previous = p
		}
		slices.Sort(hits)
		for i := 0; i+1 < len(hits); i += 2 {
			left := max(0, int(math.Ceil(hits[i]-0.5)))
			right := min(r.img.Bounds().Dx(), int(math.Ceil(hits[i+1]-0.5)))
			if !r.spend(max(0, right-left)) {
				return false
			}
			for x := left; x < right; x++ {
				r.over(x, y, c)
			}
		}
	}
	return true
}

func (r *rasterizer) over(x, y int, c color.NRGBA) {
	k := r.img.PixOffset(x, y)
	a := int(c.A)
	remain := 255 - a
	r.img.Pix[k] = uint8((int(c.R)*a + int(r.img.Pix[k])*remain + 127) / 255)
	r.img.Pix[k+1] = uint8((int(c.G)*a + int(r.img.Pix[k+1])*remain + 127) / 255)
	r.img.Pix[k+2] = uint8((int(c.B)*a + int(r.img.Pix[k+2])*remain + 127) / 255)
	r.img.Pix[k+3] = uint8(a + (int(r.img.Pix[k+3])*remain+127)/255)
}

func (r *rasterizer) stroke(points []point, item drawItem) bool {
	count := len(points) - 1
	if item.closed {
		count++
	}
	on, off := dashLengths(item)
	on, off = on*supersample, off*supersample
	radius := item.width * supersample / 2
	for i := range count {
		a, b := points[i], points[(i+1)%len(points)]
		dx, dy := b[0]-a[0], b[1]-a[1]
		length := math.Hypot(dx, dy)
		if length == 0 {
			continue
		}
		if off == 0 {
			if !r.segment(a, b, radius, item.stroke) {
				return false
			}
			continue
		}
		for start := 0.0; start < length; start += on + off {
			end := min(start+on, length)
			first, last := point{a[0] + dx*start/length, a[1] + dy*start/length}, point{a[0] + dx*end/length, a[1] + dy*end/length}
			if !r.segment(first, last, radius, item.stroke) {
				return false
			}
		}
	}
	return true
}

func (r *rasterizer) segment(a, b point, radius float64, c color.NRGBA) bool {
	x, y := b[0]-a[0], b[1]-a[1]
	n := math.Hypot(x, y)
	if n == 0 {
		return true
	}
	dx, dy := -y/n*radius, x/n*radius
	quad := []point{{a[0] + dx, a[1] + dy}, {b[0] + dx, b[1] + dy}, {b[0] - dx, b[1] - dy}, {a[0] - dx, a[1] - dy}}
	return r.fill(quad, c) && r.disc(a, radius, c) && r.disc(b, radius, c)
}

func (r *rasterizer) disc(center point, radius float64, c color.NRGBA) bool {
	circle := make([]point, 12)
	for i := range circle {
		a := float64(i) * math.Pi / 6
		circle[i] = point{center[0] + radius*math.Cos(a), center[1] + radius*math.Sin(a)}
	}
	return r.fill(circle, c)
}

func (r *rasterizer) paintImage(points []point, asset image.Image, source imageSource, opacity uint8) bool {
	minX, minY, maxX, maxY := points[0][0], points[0][1], points[0][0], points[0][1]
	for _, p := range points[1:] {
		minX, minY, maxX, maxY = min(minX, p[0]), min(minY, p[1]), max(maxX, p[0]), max(maxY, p[1])
	}
	left, right := max(0, int(math.Floor(minX))), min(r.img.Bounds().Dx(), int(math.Ceil(maxX)))
	top, bottom := max(0, int(math.Floor(minY))), min(r.img.Bounds().Dy(), int(math.Ceil(maxY)))
	if !r.spend(max(0, right-left) * max(0, bottom-top)) {
		return false
	}
	p, q, s := points[0], points[1], points[3]
	ux, uy, vx, vy := q[0]-p[0], q[1]-p[1], s[0]-p[0], s[1]-p[1]
	det := ux*vy - uy*vx
	bounds := asset.Bounds()
	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			dx, dy := float64(x)+0.5-p[0], float64(y)+0.5-p[1]
			u, v := (dx*vy-dy*vx)/det, (ux*dy-uy*dx)/det
			if !(u >= 0 && u < 1 && v >= 0 && v < 1) {
				continue
			}
			sx := min(bounds.Max.X-1, bounds.Min.X+int((source.x+u*source.width)*float64(bounds.Dx())))
			sy := min(bounds.Max.Y-1, bounds.Min.Y+int((source.y+v*source.height)*float64(bounds.Dy())))
			at := asset.At(sx, sy)
			c := color.NRGBAModel.Convert(at).(color.NRGBA)
			c.A = uint8((int(c.A)*int(opacity) + 127) / 255)
			r.over(x, y, c)
		}
	}
	return true
}
