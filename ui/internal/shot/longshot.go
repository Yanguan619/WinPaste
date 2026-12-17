//go:build !noscreencapture

package shot

import (
	"image"
)

// StitchStatus is the outcome of adding one scroll frame.
type StitchStatus int

const (
	StitchOK StitchStatus = iota
	StitchStatic
	StitchFailed
	StitchLimit
)

const (
	stitchMaxHeight = 2_000_000
	stitchSampleX   = 24
	stitchHeaderMax = 48
	// stitchMaxBytes bounds what a stitched page holds in memory. The canvas
	// is RGBA and exporting copies it, so it may not grow into hundreds of MB.
	stitchMaxBytes = 128 << 20
)

// stitcher appends scroll frames to one physical-pixel canvas. Matching uses
// the whole canvas, not just the previous frame, so a slow scroll cannot drift
// away across several steps. Fixed rows (sticky headers, blank gaps) are
// excluded from scoring, and horizontal screenshots are matched after a 90°
// rotation so one kernel covers both axes.
type stitcher struct {
	canvas     *image.RGBA
	maxH       int
	lastDY     int
	horizontal bool
	frames     int
}

func newStitcher(first *image.RGBA, horizontal bool) *stitcher {
	if first == nil {
		return nil
	}
	frame := first
	if horizontal {
		frame = rotate90(first)
	}
	s := &stitcher{maxH: stitchHeightLimit(frame.Bounds().Dx()), horizontal: horizontal}
	s.canvas = cloneRGBA(frame)
	s.frames = 1
	return s
}

// stitchHeightLimit returns how many rows a stitched canvas of width pixels
// may hold: the memory budget, or the row cap, whichever is smaller.
func stitchHeightLimit(width int) int {
	width = max(1, width)
	rows := stitchMaxBytes / 4 / width
	if rows < 1 {
		return 1
	}
	return min(stitchMaxHeight, rows)
}

// Add tries to append one captured frame. dy is how many physical pixels of
// new content were added (positive = scroll down/right).
func (s *stitcher) Add(frame *image.RGBA) (StitchStatus, int) {
	if s == nil || s.canvas == nil || frame == nil {
		return StitchFailed, 0
	}
	if s.horizontal {
		frame = rotate90(frame)
	}
	// The first frame defines the width. Later frames must keep it; a changed
	// window width is a different capture and cannot be pasted.
	if frame.Bounds().Dx() != s.canvas.Bounds().Dx() {
		return StitchFailed, 0
	}
	ch, fh := s.canvas.Bounds().Dy(), frame.Bounds().Dy()
	if fh < 32 {
		return StitchFailed, 0
	}
	header := min(stitchHeaderMax, fh/6)
	w := s.canvas.Bounds().Dx()
	margin := max(4, w/50)

	csig, cvar := rowSignatures(s.canvas, margin)
	fsig, fvar := rowSignatures(frame, margin)
	base := ch - fh

	// Vote for offsets using several high-contrast frame rows. A true match
	// makes many anchors agree; noise scatters their votes.
	votes := map[int]float64{}
	anchorCount := 0
	for i := 0; i < 6; i++ {
		fy := header + (fh-header-8)*(i+1)/7
		if fy < 0 || fy >= fh || fvar[fy] < 5 {
			continue
		}
		bestY, bestD, secondD := -1, 1<<30, 1<<30
		for cy := 0; cy < ch; cy++ {
			if cvar[cy] < 4 {
				continue
			}
			d := sigDistance(fsig[fy], csig[cy])
			if d < bestD {
				secondD = bestD
				bestD = d
				bestY = cy
			} else if d < secondD {
				secondD = d
			}
		}
		if bestY < 0 || bestD > 40 || secondD < bestD*2 {
			continue
		}
		offset := bestY - fy
		votes[offset] += 1 / (1 + float64(bestD))
		anchorCount++
	}
	if anchorCount < 2 {
		return StitchStatic, 0
	}

	bestOffset, bestVote, secondVote := 0, -1.0, 0.0
	for off, v := range votes {
		if v > bestVote {
			secondVote = bestVote
			bestVote, bestOffset = v, off
		} else if v > secondVote {
			secondVote = v
		}
	}
	// Continuity: a slow scroll keeps the last delta; accept a slightly weaker
	// vote at that offset when it is nearly as strong as the peak.
	if s.lastDY != 0 {
		want := base + s.lastDY
		if v := votes[want]; v > 0 && v >= bestVote*0.8 {
			bestOffset, bestVote = want, v
		}
	}
	if bestVote < 1.2 || (secondVote > 0 && bestVote < secondVote*1.15) {
		return StitchFailed, 0
	}

	// Refine around the voted offset with a real pixel SAD.
	bestScore, bestOff := 1e9, bestOffset
	for off := bestOffset - 2; off <= bestOffset+2; off++ {
		score, rows := overlapScore(s.canvas, frame, off, header, margin)
		if rows < 24 {
			continue
		}
		if score < bestScore {
			bestScore, bestOff = score, off
		}
	}
	if bestScore > 24 {
		return StitchFailed, 0
	}
	dy := bestOff - base
	if dy >= -1 && dy <= 1 {
		return StitchStatic, 0
	}
	var add int
	if dy > 0 {
		add = dy
	} else {
		add = -dy
	}
	if add > fh-header-16 {
		// More than the frame can explain: usually the page jumped.
		return StitchFailed, 0
	}
	if s.canvas.Bounds().Dy()+add > s.maxH {
		return StitchLimit, 0
	}
	next := image.NewRGBA(image.Rect(0, 0, w, ch+add))
	if dy > 0 {
		copyRGBA(next, image.Pt(0, 0), s.canvas, s.canvas.Bounds())
		src := image.Rect(0, fh-dy, w, fh)
		copyRGBA(next, image.Pt(0, ch), frame, src)
	} else {
		src := image.Rect(0, 0, w, add)
		copyRGBA(next, image.Pt(0, 0), frame, src)
		copyRGBA(next, image.Pt(0, add), s.canvas, s.canvas.Bounds())
	}
	s.canvas = next
	s.lastDY = dy
	s.frames++
	return StitchOK, dy
}

// Canvas returns the stitched image in screen orientation.
func (s *stitcher) Canvas() *image.RGBA {
	if s == nil || s.canvas == nil {
		return nil
	}
	if s.horizontal {
		return rotate270(s.canvas)
	}
	return cloneRGBA(s.canvas)
}

// Preview returns the canvas in screen orientation without copying it, for
// showing while stitching. Add replaces the canvas rather than drawing into
// it, so the image a preview returned stays as it is.
func (s *stitcher) Preview() *image.RGBA {
	if s == nil || s.canvas == nil {
		return nil
	}
	if s.horizontal {
		return rotate270(s.canvas)
	}
	return s.canvas
}

func (s *stitcher) Width() int {
	if s == nil || s.canvas == nil {
		return 0
	}
	return s.canvas.Bounds().Dx()
}

func (s *stitcher) Height() int {
	if s == nil || s.canvas == nil {
		return 0
	}
	return s.canvas.Bounds().Dy()
}

func (s *stitcher) Frames() int {
	if s == nil {
		return 0
	}
	return s.frames
}

// rowSignatures returns a small sampled signature and the row's contrast.
// Blank rows (contrast < 4) never participate in voting.
func rowSignatures(img *image.RGBA, margin int) ([][stitchSampleX]uint8, []int) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	sigs := make([][stitchSampleX]uint8, h)
	vars := make([]int, h)
	span := max(1, w-2*margin)
	for y := 0; y < h; y++ {
		var row [stitchSampleX]uint8
		var mean, mean2 int
		for i := 0; i < stitchSampleX; i++ {
			x := b.Min.X + margin + span*i/(stitchSampleX-1)
			if x >= b.Max.X {
				x = b.Max.X - 1
			}
			c := img.RGBAAt(x, b.Min.Y+y)
			v := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
			row[i] = uint8(v)
			mean += v
			mean2 += v * v
		}
		mean /= stitchSampleX
		mean2 /= stitchSampleX
		vars[y] = mean2 - mean*mean
		sigs[y] = row
	}
	return sigs, vars
}

func sigDistance(a, b [stitchSampleX]uint8) int {
	d := 0
	for i := 0; i < stitchSampleX; i++ {
		v := int(a[i]) - int(b[i])
		if v < 0 {
			v = -v
		}
		d += v
	}
	return d
}

// overlapScore compares one candidate alignment on every second pixel row and
// column. Rows with no contrast are skipped so a blank gap cannot win.
func overlapScore(canvas, frame *image.RGBA, offset, header, margin int) (float64, int) {
	cb, fb := canvas.Bounds(), frame.Bounds()
	w, fh := fb.Dx(), fb.Dy()
	stepX := max(1, w/160)
	rows, diff, n := 0, 0, 0
	for fy := header; fy < fh; fy += 2 {
		cy := fy + offset
		if cy < cb.Min.Y || cy >= cb.Max.Y {
			continue
		}
		var rowMean, rowMean2 int
		for x := margin; x < w-margin; x += stepX {
			c := frame.RGBAAt(fb.Min.X+x, fb.Min.Y+fy)
			v := (int(c.R)*299 + int(c.G)*587 + int(c.B)*114) / 1000
			rowMean += v
			rowMean2 += v * v
		}
		cnt := max(1, (w-2*margin+stepX-1)/stepX)
		rowMean /= cnt
		rowMean2 /= cnt
		if rowMean2-rowMean*rowMean < 4 {
			continue
		}
		for x := margin; x < w-margin; x += stepX {
			a := frame.RGBAAt(fb.Min.X+x, fb.Min.Y+fy)
			b := canvas.RGBAAt(cb.Min.X+x, cb.Min.Y+cy)
			diff += absInt(int(a.R) - int(b.R))
			diff += absInt(int(a.G) - int(b.G))
			diff += absInt(int(a.B) - int(b.B))
			n += 3
		}
		rows++
	}
	if n == 0 {
		return 1e9, 0
	}
	return float64(diff) / float64(n), rows
}

func cloneRGBA(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	copyRGBA(out, image.Pt(0, 0), src, b)
	return out
}

func copyRGBA(dst *image.RGBA, at image.Point, src *image.RGBA, r image.Rectangle) {
	sw, sh := r.Dx(), r.Dy()
	for y := 0; y < sh; y++ {
		s := src.PixOffset(r.Min.X, r.Min.Y+y)
		d := dst.PixOffset(at.X, at.Y+y)
		copy(dst.Pix[d:d+sw*4], src.Pix[s:s+sw*4])
	}
}

// rotate90 turns the image 90° counter-clockwise; rotate270 is its inverse.
// Horizontal long screenshots reuse the vertical kernel in this space.
func rotate90(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out.SetRGBA(h-1-y, x, src.RGBAAt(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

func rotate270(src *image.RGBA) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			out.SetRGBA(y, w-1-x, src.RGBAAt(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}
