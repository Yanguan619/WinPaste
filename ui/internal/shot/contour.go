//go:build !noscreencapture

package shot

import (
	"image"
	"math"
	"sort"
)

// contourBox is one edge-connected UI element found without a HWND. It is a
// physical-pixel rectangle; the overlay converts it to DIP when merging.
type contourBox struct {
	Phys image.Rectangle
}

// detectContours finds button/bubble/video-like elements in a screenshot.
//
// The pipeline is deliberately simple and allocation-light: halve the image
// (2x2 box average), Sobel magnitude on grayscale, a 3x3 dilation to join
// dashed edges, then one connected-component pass. It runs once in the
// background when the overlay opens, never per mouse move.
func detectContours(img *image.RGBA) []contourBox {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	if b.Dx() < 32 || b.Dy() < 32 {
		return nil
	}
	w, h := b.Dx()/2, b.Dy()/2
	gray := make([]uint8, w*h)
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*2
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*2
			c0 := img.RGBAAt(sx, sy)
			c1 := img.RGBAAt(sx+1, sy)
			c2 := img.RGBAAt(sx, sy+1)
			c3 := img.RGBAAt(sx+1, sy+1)
			r := (int(c0.R) + int(c1.R) + int(c2.R) + int(c3.R)) / 4
			g := (int(c0.G) + int(c1.G) + int(c2.G) + int(c3.G)) / 4
			bl := (int(c0.B) + int(c1.B) + int(c2.B) + int(c3.B)) / 4
			gray[y*w+x] = uint8((r*299 + g*587 + bl*114) / 1000)
		}
	}

	// Sobel magnitude, thresholded against the frame's own contrast so dark
	// and light themes both work.
	mag := make([]uint16, w*h)
	var sum, sum2 uint64
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			i := y*w + x
			gx := -int(gray[i-w-1]) + int(gray[i-w+1]) -
				2*int(gray[i-1]) + 2*int(gray[i+1]) -
				int(gray[i+w-1]) + int(gray[i+w+1])
			gy := -int(gray[i-w-1]) - 2*int(gray[i-w]) - int(gray[i-w+1]) +
				int(gray[i+w-1]) + 2*int(gray[i+w]) + int(gray[i+w+1])
			if gx < 0 {
				gx = -gx
			}
			if gy < 0 {
				gy = -gy
			}
			m := uint16(min(1020, gx+gy))
			mag[i] = m
			sum += uint64(m)
			sum2 += uint64(m) * uint64(m)
		}
	}
	n := uint64(max(1, (w-2)*(h-2)))
	mean := sum / n
	variance := float64(sum2)/float64(n) - float64(mean)*float64(mean)
	std := math.Sqrt(max(0, variance))
	if std < 1 {
		std = 1
	}
	thr := uint16(max(24, min(180, int(float64(mean)+1.1*std))))
	mask := make([]bool, w*h)
	for i, m := range mag {
		if m >= thr {
			mask[i] = true
		}
	}
	dilate(mask, w, h)

	// Connected components on the dilated edge mask.
	seen := make([]bool, w*h)
	stack := make([]int, 0, 1024)
	var boxes []contourBox
	full := w * h
	for start := 0; start < full; start++ {
		if !mask[start] || seen[start] {
			continue
		}
		seen[start] = true
		stack = stack[:0]
		stack = append(stack, start)
		minX, minY, maxX, maxY := start%w, start/w, start%w, start/w
		edges := 0
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			edges++
			x, y := i%w, i/w
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
			for dy := -1; dy <= 1; dy++ {
				ny := y + dy
				if ny < 0 || ny >= h {
					continue
				}
				for dx := -1; dx <= 1; dx++ {
					nx := x + dx
					if nx < 0 || nx >= w {
						continue
					}
					j := ny*w + nx
					if mask[j] && !seen[j] {
						seen[j] = true
						stack = append(stack, j)
					}
				}
			}
		}
		bw, bh := maxX-minX+1, maxY-minY+1
		area := bw * bh
		if area < 64 || area > full*9/10 {
			continue
		}
		if bw < 8 || bh < 8 || bw > w*9/10 || bh > h*9/10 {
			continue
		}
		// A long one-pixel rule or a mostly empty box is not a UI element.
		if edges*100 < area*3 || edges*100 > area*70 {
			continue
		}
		if bw > 80 && bh < 10 || bh > 80 && bw < 10 {
			continue
		}
		phys := image.Rect(
			b.Min.X+minX*2,
			b.Min.Y+minY*2,
			b.Min.X+(maxX+1)*2,
			b.Min.Y+(maxY+1)*2,
		)
		boxes = append(boxes, contourBox{Phys: phys})
	}
	sort.Slice(boxes, func(i, j int) bool {
		return boxes[i].Phys.Dx()*boxes[i].Phys.Dy() < boxes[j].Phys.Dx()*boxes[j].Phys.Dy()
	})
	if len(boxes) > 96 {
		boxes = boxes[:96]
	}
	return boxes
}

// dilate grows the mask by one pixel in x, then in y. Two separable passes
// are much cheaper than a 3x3 stencil and join nearly all dashed outlines.
func dilate(mask []bool, w, h int) {
	tmp := make([]bool, len(mask))
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			if mask[row+x] || (x > 0 && mask[row+x-1]) || (x < w-1 && mask[row+x+1]) {
				tmp[row+x] = true
			}
		}
	}
	for y := 0; y < h; y++ {
		row := y * w
		for x := 0; x < w; x++ {
			mask[row+x] = tmp[row+x] ||
				(y > 0 && tmp[row-w+x]) || (y < h-1 && tmp[row+w+x])
		}
	}
}
