package agentroom

import (
	"image/color"
	"strings"
	"unicode"
)

// Compact 5-by-7 letterforms applied as geometry in both output formats.
var glyphs = map[rune][7]byte{
	'A': {14, 17, 17, 31, 17, 17, 17}, 'B': {30, 17, 17, 30, 17, 17, 30},
	'C': {14, 17, 16, 16, 16, 17, 14}, 'D': {30, 17, 17, 17, 17, 17, 30},
	'E': {31, 16, 16, 30, 16, 16, 31}, 'F': {31, 16, 16, 30, 16, 16, 16},
	'G': {14, 17, 16, 23, 17, 17, 15}, 'H': {17, 17, 17, 31, 17, 17, 17},
	'I': {14, 4, 4, 4, 4, 4, 14}, 'J': {7, 2, 2, 2, 18, 18, 12},
	'K': {17, 18, 20, 24, 20, 18, 17}, 'L': {16, 16, 16, 16, 16, 16, 31},
	'M': {17, 27, 21, 21, 17, 17, 17}, 'N': {17, 25, 21, 19, 17, 17, 17},
	'O': {14, 17, 17, 17, 17, 17, 14}, 'P': {30, 17, 17, 30, 16, 16, 16},
	'Q': {14, 17, 17, 17, 21, 18, 13}, 'R': {30, 17, 17, 30, 20, 18, 17},
	'S': {15, 16, 16, 14, 1, 1, 30}, 'T': {31, 4, 4, 4, 4, 4, 4},
	'U': {17, 17, 17, 17, 17, 17, 14}, 'V': {17, 17, 17, 17, 17, 10, 4},
	'W': {17, 17, 17, 21, 21, 27, 17}, 'X': {17, 17, 10, 4, 10, 17, 17},
	'Y': {17, 17, 10, 4, 4, 4, 4}, 'Z': {31, 1, 2, 4, 8, 16, 31},
	'0': {14, 17, 19, 21, 25, 17, 14}, '1': {4, 12, 4, 4, 4, 4, 14},
	'2': {14, 17, 1, 2, 4, 8, 31}, '3': {30, 1, 1, 14, 1, 1, 30},
	'4': {2, 6, 10, 18, 31, 2, 2}, '5': {31, 16, 16, 30, 1, 1, 30},
	'6': {14, 16, 16, 30, 17, 17, 14}, '7': {31, 1, 2, 4, 8, 8, 8},
	'8': {14, 17, 17, 14, 17, 17, 14}, '9': {14, 17, 17, 15, 1, 1, 14},
	' ': {}, '.': {0, 0, 0, 0, 0, 6, 6}, ',': {0, 0, 0, 0, 6, 6, 4},
	'-': {0, 0, 0, 14, 0, 0, 0}, '_': {0, 0, 0, 0, 0, 0, 31},
	'+': {0, 4, 4, 31, 4, 4, 0}, '=': {0, 0, 31, 0, 31, 0, 0},
	':': {0, 6, 6, 0, 6, 6, 0}, '!': {4, 4, 4, 4, 4, 0, 4},
	'?': {14, 17, 1, 2, 4, 0, 4}, '/': {1, 2, 2, 4, 8, 8, 16},
	'(': {2, 4, 8, 8, 8, 4, 2}, ')': {8, 4, 2, 2, 2, 4, 8},
	'[': {14, 8, 8, 8, 8, 8, 14}, ']': {14, 2, 2, 2, 2, 2, 14},
	'<': {1, 2, 4, 8, 4, 2, 1}, '>': {16, 8, 4, 2, 4, 8, 16},
	'&': {12, 18, 20, 8, 21, 18, 13}, '#': {10, 10, 31, 10, 31, 10, 10},
	'\'': {4, 4, 8, 0, 0, 0, 0}, '"': {10, 10, 0, 0, 0, 0, 0},
}

func (d *drawing) addText(e Element, x, y, cx, cy, sine, cosine float64, ink color.NRGBA) error {
	text := field[string](e, "text")
	if len(text) > 4096 {
		return failure("LIMIT_EXCEEDED")
	}
	font := field[float64](e, "fontSize")
	if font == 0 {
		font = 20
	}
	if font < 1 || font > 512 {
		return failure("UNSUPPORTED_PROFILE")
	}
	lineHeight := field[float64](e, "lineHeight")
	if lineHeight <= 0 {
		lineHeight = 1.25
	}
	if lineHeight > 10 {
		return failure("UNSUPPORTED_PROFILE")
	}
	d.labels = append(d.labels, text)
	d.note("Text uses a shared 5×7 display alphabet; lower-case letters use upper-case geometry.")
	unit := font / 10
	width := field[float64](e, "width")
	for row, line := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		runes := []rune(line)
		origin := x
		lineWidth := float64(len(runes)) * unit * 6
		switch field[string](e, "textAlign") {
		case "center":
			origin += (width - lineWidth) / 2
		case "right":
			origin += width - lineWidth
		}
		for col, char := range runes {
			glyph, ok := glyphs[unicode.ToUpper(char)]
			if !ok {
				d.note("Some text characters use a visible replacement glyph.")
				glyph = [7]byte{31, 17, 17, 17, 17, 17, 31}
			}
			for gy, bits := range glyph {
				for gx := range 5 {
					if bits&(1<<uint(4-gx)) == 0 {
						continue
					}
					points := rectangle(origin+float64(col*6+gx)*unit, y+float64(row)*font*lineHeight+float64(gy)*unit, unit, unit)
					for i, p := range points {
						points[i] = rotatePoint(p, cx, cy, sine, cosine)
					}
					d.items = append(d.items, drawItem{points: points, closed: true, fill: ink})
					if len(d.items) > maxDrawingItems {
						return failure("LIMIT_EXCEEDED")
					}
				}
			}
		}
	}
	return nil
}
