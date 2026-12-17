//go:build !noscreencapture

package rec

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

const (
	annotPaletteW = 470
	annotPaletteH = 40
	annotMaxW     = 1920
	annotMaxH     = 1080
)

func annotTempPath() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "WinPaste", "recordings")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, fmt.Sprintf("annot-%d.png", time.Now().UnixNano()))
}

// renderAnnotPNG rasterizes the marks at up to 1920x1080 and writes the layer
// atomically, so the engine never reads a half-written file.
func renderAnnotPNG(path string, w, h int, marks []recMark) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("bad annotation size %dx%d", w, h)
	}
	scale := 1.0
	if w > annotMaxW || h > annotMaxH {
		scale = math.Min(float64(annotMaxW)/float64(w), float64(annotMaxH)/float64(h))
	}
	rw := max(2, int(math.Round(float64(w)*scale)))
	rh := max(2, int(math.Round(float64(h)*scale)))
	img := image.NewRGBA(image.Rect(0, 0, rw, rh))
	for _, m := range marks {
		drawMarkImage(img, m, scale)
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func drawMarkImage(img *image.RGBA, m recMark, scale float64) {
	col := color.RGBA{R: m.ink.R, G: m.ink.G, B: m.ink.B, A: 255}
	width := max(1, int(math.Round(float64(m.width)*scale)))
	pts := make([]image.Point, len(m.pts))
	for i, pt := range m.pts {
		pts[i] = image.Pt(int(math.Round(float64(pt.X)*scale)), int(math.Round(float64(pt.Y)*scale)))
	}
	switch m.kind {
	case annRect:
		if len(pts) < 2 {
			return
		}
		strokeLine(img, pts[0], image.Pt(pts[1].X, pts[0].Y), width, col)
		strokeLine(img, image.Pt(pts[1].X, pts[0].Y), pts[1], width, col)
		strokeLine(img, pts[1], image.Pt(pts[0].X, pts[1].Y), width, col)
		strokeLine(img, image.Pt(pts[0].X, pts[1].Y), pts[0], width, col)
	case annArrow:
		if len(pts) < 2 {
			return
		}
		strokeLine(img, pts[0], pts[1], width, col)
		dx := float64(pts[0].X - pts[1].X)
		dy := float64(pts[0].Y - pts[1].Y)
		length := math.Hypot(dx, dy)
		if length < 1 {
			return
		}
		ux, uy := dx/length, dy/length
		size := float64(width)*3.2*scale + 6*scale
		left := image.Pt(
			pts[1].X+int(math.Round(ux*size-uy*size*0.55)),
			pts[1].Y+int(math.Round(uy*size+ux*size*0.55)))
		right := image.Pt(
			pts[1].X+int(math.Round(ux*size+uy*size*0.55)),
			pts[1].Y+int(math.Round(uy*size-ux*size*0.55)))
		fillTriangle(img, pts[1], left, right, col)
	case annPen:
		for i := 1; i < len(pts); i++ {
			strokeLine(img, pts[i-1], pts[i], width, col)
		}
	case annNumber:
		if len(pts) == 0 {
			return
		}
		r := int(math.Round(float64(numberRadius(m.width)) * scale))
		fillCircle(img, pts[0], r, col)
		drawNumber(img, pts[0], r, strconv.Itoa(m.num))
	}
}

func strokeLine(img *image.RGBA, a, b image.Point, width int, col color.RGBA) {
	dx := abs(b.X - a.X)
	dy := abs(b.Y - a.Y)
	n := max(dx, dy)
	r := max(1, width/2)
	if n == 0 {
		fillCircle(img, a, r, col)
		return
	}
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		x := int(math.Round(float64(a.X) + float64(b.X-a.X)*t))
		y := int(math.Round(float64(a.Y) + float64(b.Y-a.Y)*t))
		fillCircle(img, image.Pt(x, y), r, col)
	}
}

func fillCircle(img *image.RGBA, c image.Point, r int, col color.RGBA) {
	if r <= 0 {
		return
	}
	b := img.Bounds()
	for y := c.Y - r; y <= c.Y+r; y++ {
		for x := c.X - r; x <= c.X+r; x++ {
			if x < b.Min.X || y < b.Min.Y || x >= b.Max.X || y >= b.Max.Y {
				continue
			}
			dx, dy := x-c.X, y-c.Y
			if dx*dx+dy*dy <= r*r {
				img.SetRGBA(x, y, col)
			}
		}
	}
}

func fillTriangle(img *image.RGBA, a, b, c image.Point, col color.RGBA) {
	minX := min(a.X, min(b.X, c.X))
	maxX := max(a.X, max(b.X, c.X))
	minY := min(a.Y, min(b.Y, c.Y))
	maxY := max(a.Y, max(b.Y, c.Y))
	bounds := img.Bounds()
	area := float64((b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X))
	if math.Abs(area) < 0.5 {
		return
	}
	for y := max(minY, bounds.Min.Y); y <= min(maxY, bounds.Max.Y-1); y++ {
		for x := max(minX, bounds.Min.X); x <= min(maxX, bounds.Max.X-1); x++ {
			w0 := float64((b.X-x)*(c.Y-y) - (b.Y-y)*(c.X-x))
			w1 := float64((c.X-x)*(a.Y-y) - (c.Y-y)*(a.X-x))
			w2 := float64((a.X-x)*(b.Y-y) - (a.Y-y)*(b.X-x))
			if (w0 >= 0 && w1 >= 0 && w2 >= 0) || (w0 <= 0 && w1 <= 0 && w2 <= 0) {
				img.SetRGBA(x, y, col)
			}
		}
	}
}

// 3x5 digits keep the exported numbers legible without a font dependency.
var digitRows = [10][5]string{
	{"111", "101", "101", "101", "111"},
	{"010", "110", "010", "010", "111"},
	{"111", "001", "111", "100", "111"},
	{"111", "001", "111", "001", "111"},
	{"101", "101", "111", "001", "001"},
	{"111", "100", "111", "001", "111"},
	{"111", "100", "111", "101", "111"},
	{"111", "001", "001", "010", "010"},
	{"111", "101", "111", "101", "111"},
	{"111", "101", "111", "001", "111"},
}

func drawNumber(img *image.RGBA, center image.Point, radius int, text string) {
	pixel := max(2, radius/5)
	digitW := 3 * pixel
	gap := pixel
	total := len(text)*digitW + (len(text)-1)*gap
	startX := center.X - total/2
	startY := center.Y - (5*pixel)/2
	white := color.RGBA{255, 255, 255, 255}
	for i, ch := range text {
		if ch < '0' || ch > '9' {
			continue
		}
		rows := digitRows[ch-'0']
		ox := startX + i*(digitW+gap)
		for row := 0; row < 5; row++ {
			for col := 0; col < 3; col++ {
				if rows[row][col] != '1' {
					continue
				}
				for dy := 0; dy < pixel; dy++ {
					for dx := 0; dx < pixel; dx++ {
						x, y := ox+col*pixel+dx, startY+row*pixel+dy
						if image.Pt(x, y).In(img.Bounds()) {
							img.SetRGBA(x, y, white)
						}
					}
				}
			}
		}
	}
}
