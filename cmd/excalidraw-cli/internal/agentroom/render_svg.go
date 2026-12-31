package agentroom

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"image/color"
	"strings"
)

func renderSVG(d drawing, size ImageResult) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"%d\" height=\"%d\" viewBox=\"%.4f %.4f %d %d\">\n",
		size.Width, size.Height, d.min[0], d.min[1], size.Width, size.Height)
	if len(d.labels) > 0 {
		out.WriteString("<title>")
		_ = xml.EscapeText(&out, []byte(strings.Join(d.labels, " / ")))
		out.WriteString("</title>\n")
	}
	fmt.Fprintf(&out, "<rect x=\"%.4f\" y=\"%.4f\" width=\"%d\" height=\"%d\" %s/>\n", d.min[0], d.min[1], size.Width, size.Height, svgColor("fill", d.background))
	for _, item := range d.items {
		if item.asset != nil {
			writeSVGImage(&out, item)
			continue
		}
		out.WriteString("<path d=\"")
		for i, p := range item.points {
			command := 'L'
			if i == 0 {
				command = 'M'
			}
			fmt.Fprintf(&out, "%c%.4f %.4f ", command, p[0], p[1])
		}
		if item.closed {
			out.WriteByte('Z')
		}
		fmt.Fprintf(&out, "\" %s %s stroke-width=\"%.4f\" stroke-linecap=\"round\" stroke-linejoin=\"round\"",
			svgColor("fill", item.fill), svgColor("stroke", item.stroke), item.width)
		on, off := dashLengths(item)
		if off != 0 {
			fmt.Fprintf(&out, " stroke-dasharray=\"%.4f %.4f\"", on, off)
		}
		out.WriteString("/>\n")
	}
	out.WriteString("</svg>\n")
	return out.Bytes()
}

func writeSVGImage(out *bytes.Buffer, item drawItem) {
	p, q, r := item.points[0], item.points[1], item.points[3]
	transform := fmt.Sprintf("opacity=\"%.4f\" transform=\"matrix(%.4f %.4f %.4f %.4f %.4f %.4f)\"",
		float64(item.fill.A)/255, q[0]-p[0], q[1]-p[1], r[0]-p[0], r[1]-p[1], p[0], p[1])
	source := item.source
	if source != fullImage {
		fmt.Fprintf(out, "<g %s><svg x=\"0\" y=\"0\" width=\"1\" height=\"1\" viewBox=\"%.12g %.12g %.12g %.12g\" preserveAspectRatio=\"none\" overflow=\"hidden\">",
			transform, source.x, source.y, source.width, source.height)
	}
	out.WriteString("<image x=\"0\" y=\"0\" width=\"1\" height=\"1\" preserveAspectRatio=\"none\" ")
	if source == fullImage {
		out.WriteString(transform + " ")
	}
	out.WriteString("href=\"")
	_ = xml.EscapeText(out, []byte(item.asset.url))
	out.WriteString("\"/>")
	if source != fullImage {
		out.WriteString("</svg></g>")
	}
	out.WriteByte('\n')
}

func svgColor(name string, c color.NRGBA) string {
	if c.A == 0 {
		return name + "=\"none\""
	}
	return fmt.Sprintf("%s=\"#%02x%02x%02x\" %s-opacity=\"%.4f\"", name, c.R, c.G, c.B, name, float64(c.A)/255)
}

func dashLengths(item drawItem) (on, off float64) {
	switch item.dash {
	case "dashed":
		return max(4, item.width*4), max(3, item.width*2)
	case "dotted":
		return max(1, item.width), max(3, item.width*2)
	default:
		return 0, 0
	}
}
