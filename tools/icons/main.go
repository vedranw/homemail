// Command icons draws the app's icons, the envelope of the header on a blue
// square, as the PNG files a phone wants for an installed app:
//
//	go run ./tools/icons
//
// It writes them into web/. They are committed; run it again only to
// change the design. Only the standard library is used: each shape is
// described by its distance from a point (negative inside), and every pixel
// is sampled 4×4 times so the edges come out smooth.
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// The accent blue of the light theme, and white.
var (
	blue  = color.NRGBA{0x25, 0x63, 0xeb, 0xff}
	white = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

// icon is one file to draw.
type icon struct {
	name string
	size int
	// full fills the whole square, for icons the system rounds or cuts
	// itself (maskable, iOS); otherwise the square has rounded corners and
	// is transparent around them.
	full bool
	// scale shrinks the envelope: a maskable icon must keep its picture in
	// the middle 80%, which any mask leaves.
	scale float64
}

func main() {
	icons := []icon{
		{"icon-192.png", 192, false, 1},
		{"icon-512.png", 512, false, 1},
		{"icon-maskable-512.png", 512, true, 0.8},
		{"apple-touch-icon.png", 180, true, 1},
	}
	for _, ic := range icons {
		path := filepath.Join("web", ic.name)
		if err := write(path, draw(ic)); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		fmt.Println("wrote", path)
	}
}

func write(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// draw paints one icon. Coordinates go from 0 to 1 across the square.
func draw(ic icon) *image.NRGBA {
	const samples = 4 // per side, per pixel
	img := image.NewNRGBA(image.Rect(0, 0, ic.size, ic.size))
	px := 1 / float64(ic.size)
	for y := range ic.size {
		for x := range ic.size {
			var bg, fg float64 // how much of the pixel each covers
			for sy := range samples {
				for sx := range samples {
					u := (float64(x) + (float64(sx)+0.5)/samples) * px
					v := (float64(y) + (float64(sy)+0.5)/samples) * px
					if ic.full || roundedSquare(u, v) <= 0 {
						bg++
						if envelope(u, v, ic.scale) <= 0 {
							fg++
						}
					}
				}
			}
			n := float64(samples * samples)
			img.SetNRGBA(x, y, mix(bg/n, fg/n))
		}
	}
	return img
}

// mix gives the colour of a pixel bg covered by the background and fg (a
// part of it) by the envelope.
func mix(bg, fg float64) color.NRGBA {
	if bg == 0 {
		return color.NRGBA{}
	}
	t := fg / bg // white over blue, within the background
	c := func(a, b uint8) uint8 { return uint8(math.Round(float64(a)*(1-t) + float64(b)*t)) }
	return color.NRGBA{c(blue.R, white.R), c(blue.G, white.G), c(blue.B, white.B), uint8(math.Round(bg * 255))}
}

// roundedSquare is the background: the whole square with rounded corners.
func roundedSquare(u, v float64) float64 {
	return roundedBox(u, v, 0.5, 0.5, 0.5, 0.5, 0.22)
}

// envelope is the white drawing: the outline of an envelope and its flap,
// lines 6% of the icon wide, around the middle, shrunk by scale.
func envelope(u, v, scale float64) float64 {
	// Shrink around the middle by stretching the point away from it.
	u, v = 0.5+(u-0.5)/scale, 0.5+(v-0.5)/scale
	const half = 0.03 // half the line width
	outline := math.Abs(roundedBox(u, v, 0.5, 0.5, 0.28, 0.2, 0.05)) - half
	// The flap: from the top corners to just below the middle.
	left := segment(u, v, 0.25, 0.34, 0.5, 0.52) - half
	right := segment(u, v, 0.75, 0.34, 0.5, 0.52) - half
	return math.Min(outline, math.Min(left, right))
}

// roundedBox is the distance from (u, v) to a box with the given middle,
// half width and height, and corner radius: negative inside.
func roundedBox(u, v, cx, cy, hw, hh, r float64) float64 {
	qx := math.Abs(u-cx) - hw + r
	qy := math.Abs(v-cy) - hh + r
	outside := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	inside := math.Min(math.Max(qx, qy), 0)
	return outside + inside - r
}

// segment is the distance from (u, v) to the line from (ax, ay) to (bx, by).
func segment(u, v, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((u-ax)*dx + (v-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(u-(ax+t*dx), v-(ay+t*dy))
}
