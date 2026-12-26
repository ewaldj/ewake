package core

import (
	"image"
	"image/color"
	"math"
	"strconv"
)

// Online (not a UI call) returns the number of saved hosts that are online.
func Online(s *Service) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, h := range s.d.Hosts {
		if s.status[h.ID].State == "online" {
			n++
		}
	}
	return n
}

// 3x5 pixel glyphs, one row per number, left pixel = 4
var badgeGlyphs = map[rune][5]int{
	'0': {7, 5, 5, 5, 7}, '1': {2, 6, 2, 2, 7}, '2': {7, 1, 7, 4, 7}, '3': {7, 1, 7, 1, 7}, '4': {5, 5, 7, 1, 1},
	'5': {7, 4, 7, 1, 7}, '6': {7, 4, 7, 5, 7}, '7': {7, 1, 1, 1, 1}, '8': {7, 5, 7, 5, 7}, '9': {7, 5, 7, 1, 7},
	'+': {0, 2, 7, 2, 0},
}

// BadgeImage draws the number for the Windows taskbar, where the system does
// not draw one. Whole pixels keep it readable at 16x16. Above 99 it is "99+".
func BadgeImage(n, size int) *image.NRGBA {
	text := strconv.Itoa(n)
	if n > 99 {
		text = "99+"
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	half := float64(size) / 2
	r := half // circle for one digit, rounded square for more
	if len(text) > 1 {
		r = half * 0.6
	}
	for y := range size {
		for x := range size {
			dx := math.Max(0, math.Abs(float64(x)+0.5-half)-(half-r))
			dy := math.Max(0, math.Abs(float64(y)+0.5-half)-(half-r))
			a := math.Min(1, math.Max(0, r-math.Hypot(dx, dy)+0.5))
			img.SetNRGBA(x, y, color.NRGBA{0xD9, 0x2D, 0x20, uint8(a*255 + 0.5)})
		}
	}
	cells := len(text)*4 - 1
	sx := max(1, min(size/cells, size/8))
	sy := max(1, min(size*7/10/5, sx*2))
	left, top := (size-cells*sx)/2, (size-5*sy)/2
	for i, c := range text {
		for row, bits := range badgeGlyphs[c] {
			for col := range 3 {
				if bits&(4>>col) == 0 {
					continue
				}
				for y := range sy {
					for x := range sx {
						img.SetNRGBA(left+(i*4+col)*sx+x, top+row*sy+y, color.NRGBA{255, 255, 255, 255})
					}
				}
			}
		}
	}
	return img
}
