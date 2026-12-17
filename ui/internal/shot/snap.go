//go:build !noscreencapture

package shot

import (
	"image"
	"strings"
)

// snapTarget is one smart-snapshot candidate: a top-level window or a child
// element inside it. Rect is in overlay DIPs, Phys in absolute screen pixels.
type snapTarget struct {
	HWND   uintptr
	Parent uintptr
	PID    uint32
	// Z is the owning window's top-level Z order (0 = topmost). Elements
	// inherit it so overlap hit-testing never picks a window behind the one
	// the user is actually pointing at.
	Z       int
	AppName string
	ExePath string
	Class   string
	Title   string
	Rect    rectF
	Phys    image.Rectangle
	Element bool
	Contour bool
	// UIA marks an element found through UI Automation: modern self-drawn
	// apps (Chrome, VS Code, Explorer) expose their controls that way, with
	// no child HWND to enumerate.
	UIA  bool
	Area float64
}

// label is what the hover badge and the capture HUD show.
func (t snapTarget) label() string {
	app := strings.TrimSpace(t.AppName)
	title := strings.TrimSpace(t.Title)
	if t.Contour {
		size := " " + itoa(t.Phys.Dx()) + "×" + itoa(t.Phys.Dy())
		if app != "" {
			return "轮廓 · " + app + size
		}
		return "轮廓" + size
	}
	if t.UIA {
		role := strings.TrimSpace(t.Class)
		name := strings.TrimSpace(t.Title)
		switch {
		case role != "" && name != "" && !strings.EqualFold(role, name):
			return "元素 · " + role + " " + name
		case name != "":
			return "元素 · " + name
		case role != "":
			return "元素 · " + role
		}
	}
	if t.Element {
		if app != "" && title != "" {
			return "元素 · " + app + " — " + title
		}
		if title != "" {
			return "元素 · " + title
		}
	}
	switch {
	case app != "" && title != "" && !strings.EqualFold(app, title):
		return app + " — " + title
	case title != "":
		return title
	case app != "":
		return app
	default:
		return t.Class
	}
}

// physToDip maps an absolute physical rectangle into overlay DIPs.
func physToDip(r image.Rectangle, monitor image.Rectangle, scale float64) rectF {
	if scale <= 0 {
		scale = 1
	}
	return rectF{
		X: float64(r.Min.X-monitor.Min.X) / scale,
		Y: float64(r.Min.Y-monitor.Min.Y) / scale,
		W: float64(r.Dx()) / scale,
		H: float64(r.Dy()) / scale,
	}
}

// pickSnapTarget returns the topmost top-level window containing the point.
// Children never win here: PixPin's default snap is the application window,
// and Tab is what descends into its elements.
func pickSnapTarget(targets []snapTarget, x, y float32) int {
	best := -1
	for i := range targets {
		if targets[i].Element || !pointInRect(targets[i].Rect, x, y) {
			continue
		}
		if best < 0 || targets[i].Z < targets[best].Z ||
			(targets[i].Z == targets[best].Z && targets[i].Area < targets[best].Area) {
			best = i
		}
	}
	return best
}

// pickAnyTarget is the right-click rule: snap to the smallest element of the
// topmost window under the cursor, including contours, instead of stopping at
// the window. Elements from a window behind it never win.
func pickAnyTarget(targets []snapTarget, x, y float32) int {
	win := pickSnapTarget(targets, x, y)
	if win < 0 {
		return -1
	}
	best := win
	for i := range targets {
		if !targets[i].Element || targets[i].Parent != targets[win].HWND ||
			!pointInRect(targets[i].Rect, x, y) {
			continue
		}
		if targets[i].Area < targets[best].Area {
			best = i
		}
	}
	return best
}

// targetsUnderPoint lists the window under the point first, then its elements
// from smallest to largest. This is the Tab cycle order.
func targetsUnderPoint(targets []snapTarget, x, y float32) []int {
	win := pickSnapTarget(targets, x, y)
	if win < 0 {
		return nil
	}
	order := []int{win}
	var contours, kids []int
	for i := range targets {
		if !targets[i].Element || targets[i].Parent != targets[win].HWND {
			continue
		}
		if pointInRect(targets[i].Rect, x, y) {
			if targets[i].Contour {
				contours = append(contours, i)
			} else {
				kids = append(kids, i)
			}
		}
	}
	for _, list := range [][]int{contours, kids} {
		for i := 1; i < len(list); i++ {
			for j := i; j > 0 && targets[list[j]].Area < targets[list[j-1]].Area; j-- {
				list[j], list[j-1] = list[j-1], list[j]
			}
		}
	}
	return append(append(order, contours...), kids...)
}

// nextUnderPoint advances the Tab cycle, wrapping after the last element.
func nextUnderPoint(targets []snapTarget, current int, x, y float32) int {
	list := targetsUnderPoint(targets, x, y)
	if len(list) == 0 {
		return -1
	}
	for i, idx := range list {
		if idx == current {
			return list[(i+1)%len(list)]
		}
	}
	return list[0]
}

// pickSnapAt keeps an already-descended Tab target when the cursor is still
// inside it; otherwise it falls back to the containing top-level window.
func pickSnapAt(targets []snapTarget, current int, x, y float32) int {
	if current >= 0 && current < len(targets) && pointInRect(targets[current].Rect, x, y) {
		return current
	}
	return pickSnapTarget(targets, x, y)
}

// pickHoverTarget is the hover rule: the most specific control under the
// pointer, falling back to its top-level window. A Tab-pinned target stays
// while the pointer is inside it, so descending into a window does not get
// yanked back by the next mouse move.
//
// Elements that cover nearly the whole window (a browser's page pane, a
// window's render surface) are not interesting — they look identical to the
// window — so the window itself wins there.
func pickHoverTarget(targets []snapTarget, x, y float32) int {
	win := pickSnapTarget(targets, x, y)
	if win < 0 {
		return -1
	}
	winArea := targets[win].Area
	best, bestUIA := -1, -1
	for i := range targets {
		t := targets[i]
		if !t.Element || t.Parent != targets[win].HWND || !pointInRect(t.Rect, x, y) {
			continue
		}
		if t.Area >= winArea*0.92 || t.Phys.Dx() < 16 || t.Phys.Dy() < 12 {
			continue
		}
		if t.UIA && (bestUIA < 0 || t.Area < targets[bestUIA].Area) {
			bestUIA = i
		}
		if best < 0 || t.Area < targets[best].Area {
			best = i
		}
	}
	if bestUIA >= 0 {
		return bestUIA
	}
	if best >= 0 {
		return best
	}
	return win
}

// cycleSnapTarget moves through candidates. The list is sorted by area
// ascending, so Tab visits elements before their windows and wraps around.
func cycleSnapTarget(n, current int) int {
	if n <= 0 {
		return -1
	}
	if current < 0 || current >= n-1 {
		return 0
	}
	return current + 1
}

// sortSnapTargets orders small elements first, then larger windows, and drops
// duplicates caused by nested child enumeration.
func sortSnapTargets(targets []snapTarget) []snapTarget {
	seen := make(map[image.Rectangle]bool, len(targets))
	out := targets[:0]
	for _, t := range targets {
		if t.Phys.Dx() < 12 || t.Phys.Dy() < 12 {
			continue
		}
		if seen[t.Phys] {
			continue
		}
		seen[t.Phys] = true
		t.Area = float64(t.Phys.Dx() * t.Phys.Dy())
		out = append(out, t)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Area < out[j-1].Area; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	// Keep every top-level window even when a page produces many elements:
	// losing the application window would make Tab unable to return to it.
	if len(out) > 160 {
		kept := out[:0]
		elements := 0
		for _, t := range out {
			if !t.Element {
				kept = append(kept, t)
			} else if elements < 96 {
				kept = append(kept, t)
				elements++
			}
		}
		out = kept
	}
	return out
}
