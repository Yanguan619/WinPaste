//go:build !noscreencapture

package shot

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Options are the screenshot-related settings the engine persists. The panel
// sends its snapshot after every change; missing keys keep the defaults.
type Options struct {
	// DataDir is the engine's app data directory, used for shot history.
	DataDir string
	// QuickAction runs right after a drag: annotate | copy | pin | save | ocr.
	QuickAction string
	AutoPaste   bool
	History     int
	Selections  int
	Corner      float64
	Border      bool
	Shadow      bool
	Cursor      bool
	OcrLang     string
	ToolOrder   []toolKind
	HiddenTools []toolKind
}

func defaultOptions() Options {
	return Options{
		QuickAction: "annotate",
		History:     100,
		Selections:  100,
		Cursor:      true,
		ToolOrder:   defaultToolOrder(),
	}
}

func parseOptions(m map[string]string) Options {
	o := defaultOptions()
	if v := strings.TrimSpace(m["app.data_path"]); v != "" {
		o.DataDir = v
	}
	switch strings.TrimSpace(m["app.shot_quick_action"]) {
	case "copy", "pin", "save", "ocr":
		o.QuickAction = strings.TrimSpace(m["app.shot_quick_action"])
	case "", "annotate":
		o.QuickAction = "annotate"
	}
	o.AutoPaste = m["app.shot_auto_paste"] == "true"
	o.Border = m["app.shot_border"] == "true"
	o.Shadow = m["app.shot_shadow"] == "true"
	o.Cursor = m["app.shot_cursor"] != "false"
	if n, err := strconv.Atoi(m["app.shot_history_limit"]); err == nil {
		o.History = max(0, min(n, 500))
	}
	if n, err := strconv.Atoi(m["app.shot_selection_limit"]); err == nil {
		o.Selections = max(0, min(n, 500))
	}
	if n, err := strconv.ParseFloat(m["app.shot_corner_radius"], 64); err == nil {
		o.Corner = max(0, min(n, 28))
	}
	o.OcrLang = strings.TrimSpace(m["app.ocr_lang"])
	if order := parseToolOrder(m["app.shot_tool_order"]); len(order) > 0 {
		o.ToolOrder = order
	}
	o.HiddenTools = parseToolOrder(m["app.shot_hidden_tools"])
	return o
}

// nudgeSelection applies the arrow-key pixel nudge. Plain arrows move the
// whole selection, Shift shrinks it from that edge, Ctrl grows it. step is in
// DIPs so callers pass 1/DPI to make it exactly one physical pixel.
func nudgeSelection(r rectF, key ui.Key, mods ui.Modifiers, step, winW, winH float64) (rectF, bool) {
	if step <= 0 {
		step = 1
	}
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	grow := mods&ui.Ctrl != 0
	shrink := mods&ui.Shift != 0
	switch key {
	case ui.KeyLeft:
		switch {
		case shrink:
			x0 += step
		case grow:
			x0 -= step
		default:
			x0 -= step
			x1 -= step
		}
	case ui.KeyRight:
		switch {
		case shrink:
			x1 -= step
		case grow:
			x1 += step
		default:
			x0 += step
			x1 += step
		}
	case ui.KeyUp:
		switch {
		case shrink:
			y0 += step
		case grow:
			y0 -= step
		default:
			y0 -= step
			y1 -= step
		}
	case ui.KeyDown:
		switch {
		case shrink:
			y1 -= step
		case grow:
			y1 += step
		default:
			y0 += step
			y1 += step
		}
	default:
		return r, false
	}
	const minSize = 1
	if x1-x0 < minSize {
		if shrink {
			x0 = x1 - minSize
		} else {
			x1 = x0 + minSize
		}
	}
	if y1-y0 < minSize {
		if shrink {
			y0 = y1 - minSize
		} else {
			y1 = y0 + minSize
		}
	}
	// Moving clamps the whole rectangle; growing clamps only the changed edge.
	if x0 < 0 {
		if !shrink && !grow {
			x1 -= x0
		}
		x0 = 0
	}
	if y0 < 0 {
		if !shrink && !grow {
			y1 -= y0
		}
		y0 = 0
	}
	if x1 > winW {
		if !shrink && !grow {
			x0 -= x1 - winW
		}
		x1 = winW
	}
	if y1 > winH {
		if !shrink && !grow {
			y0 -= y1 - winH
		}
		y1 = winH
	}
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > winW {
		x1 = winW
	}
	if y1 > winH {
		y1 = winH
	}
	return rectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}, true
}

// withAspect keeps a width/height edit inside the locked ratio.
func withAspect(w, h, ratio float64) (float64, float64) {
	if ratio <= 0 || w <= 0 || h <= 0 {
		return w, h
	}
	if w/h > ratio {
		return h * ratio, h
	}
	return w, w / ratio
}
