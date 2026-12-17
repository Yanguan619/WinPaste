package panel

import (
	"math"
	"os"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
)

// palette mirrors the Fluent theme variables of the original frontend
// (src/styles/themes/fluent.css + base.css).
type palette struct {
	surface, toolbar       s.Color
	border, divider        s.Color
	panelBorder            s.Color
	panelDivider           s.Color
	element                s.Color
	card, cardBorder       s.Color
	cardHover              s.Color
	sel, selBorder         s.Color
	text, muted, faint     s.Color
	accent, chip, chipText s.Color
	buttonBorder           s.Color
	inputBg, inputBorder   s.Color
	swTrack, swBorder      s.Color
	swKnob                 s.Color
	notice, noticeText     s.Color
}

func (p *Panel) palette() palette {
	pal := p.basePalette()
	if !micaEnabled() {
		return pal
	}
	// Mica simulation: backdropOf puts a blurred screenshot under the panel,
	// then these alpha layers tint it as the original CSS does.
	if p.dark {
		pal.toolbar = s.RGBA(32, 32, 32, 0.85)
		pal.card = s.RGBA(255, 255, 255, 0.04)
		pal.cardHover = s.RGBA(255, 255, 255, 0.08)
	} else {
		pal.toolbar = s.RGBA(255, 255, 255, 0.85)
		pal.card = s.RGBA(255, 255, 255, 0.70)
		pal.cardHover = s.RGBA(0, 0, 0, 0.015)
	}
	return pal
}

// micaEnabled reports the opt-in switch of the simulated Mica backdrop. The
// effect is still an experiment: WINPASTE_UI_MICA=0 turns it off like an unset
// variable, while any other value turns it on.
func micaEnabled() bool {
	return micaOn()
}

// micaOn is read on each frame the palette is built; the environment does not
// change while the process runs, so ask it once.
var micaOn = sync.OnceValue(func() bool { return envOn("WINPASTE_UI_MICA") })

func envOn(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "", "0", "false", "off", "no":
		return false
	}
	return true
}

func (p *Panel) basePalette() palette {
	if p.dark {
		return palette{
			// --bg-content / --bg-toolbar / --bg-input / --bg-element
			surface:      s.RGBA(32, 32, 32, 1), // bg-content rgba(32,32,32,0.85)
			toolbar:      s.RGBA(32, 32, 32, 1), // bg-toolbar
			border:       s.RGBA(255, 255, 255, 0.10),
			panelBorder:  s.RGBA(255, 255, 255, 0.10),
			panelDivider: s.RGBA(255, 255, 255, 0.10),
			element:      s.RGBA(41, 41, 41, 1), // --bg-element 0.04 white over 32
			// 原版的边框是 0.667px，Chromium 把它摊成 2~3 行的淡线；mygo 只能画
			// 整数 1px，所以把 alpha 按 1/3 左右压下来，视觉上才是同一条细线。
			divider:    s.RGBA(255, 255, 255, 0.03),
			card:       s.RGBA(41, 41, 41, 1), // --bg-element 叠在 32,32,32 上
			cardBorder: s.RGBA(255, 255, 255, 0.08),
			cardHover:  s.RGBA(48, 48, 48, 1),
			// --card-selected-background: rgba(accent, 0.12)
			sel:          blend(s.RGBA(96, 205, 255, 1), s.RGBA(41, 41, 41, 1), 0.12),
			selBorder:    s.RGBA(96, 205, 255, 1),
			text:         s.RGBA(255, 255, 255, 1),
			muted:        s.RGBA(255, 255, 255, 0.78),
			faint:        s.RGBA(255, 255, 255, 0.54),
			accent:       s.RGBA(96, 205, 255, 1),
			chip:         s.RGBA(50, 50, 50, 1), // --bg-button 0.08 white 叠在 32 上（chip 自身再乘 0.7 透明度）
			chipText:     s.RGBA(255, 255, 255, 0.78),
			buttonBorder: s.RGBA(255, 255, 255, 0.15),
			inputBg:      s.RGBA(255, 255, 255, 0.06),
			inputBorder:  s.RGBA(255, 255, 255, 0.05),
			// .toggle: --bg-element / --border-light / --text-primary at 0.8.
			swTrack:    s.RGBA(41, 41, 41, 1),
			swBorder:   s.RGBA(54, 54, 54, 1),
			swKnob:     s.RGBA(215, 215, 215, 1),
			notice:     blend(s.RGBA(96, 205, 255, 1), s.RGBA(32, 32, 32, 1), 0.12),
			noticeText: s.RGBA(255, 255, 255, 0.86),
		}
	}
	return palette{
		surface:      s.RGBA(255, 255, 255, 1), // bg-content #ffffff
		toolbar:      s.RGBA(255, 255, 255, 1), // fluent: bg-toolbar rgba(255,255,255,0.85) 叠白底
		border:       s.RGBA(0, 0, 0, 0.12),
		panelBorder:  s.RGBA(0, 0, 0, 0.06),
		panelDivider: s.RGBA(0, 0, 0, 0.05),
		element:      s.RGBA(249, 249, 249, 1), // --bg-element #f9f9f9
		// 同深色：CSS 的 0.667px 描边在 1px 下要减到约 1/3 才等价。
		divider:      s.RGBA(0, 0, 0, 0.03),
		card:         s.RGBA(255, 255, 255, 1), // 卡片 0.7 白叠在 0.85 白上≈白
		cardBorder:   s.RGBA(0, 0, 0, 0.045),
		cardHover:    s.RGBA(250, 250, 250, 1),
		sel:          blend(s.RGBA(0, 103, 192, 1), s.RGBA(255, 255, 255, 1), 0.12),
		selBorder:    s.RGBA(0, 103, 192, 1),
		text:         s.RGBA(27, 27, 27, 1),
		muted:        s.RGBA(93, 93, 93, 1),
		faint:        s.RGBA(112, 112, 112, 1),
		accent:       s.RGBA(0, 103, 192, 1),
		chip:         s.RGBA(255, 255, 255, 1), // --bg-button 叠白底
		chipText:     s.RGBA(93, 93, 93, 1),
		buttonBorder: s.RGBA(0, 0, 0, 0.08),
		inputBg:      s.RGBA(255, 255, 255, 1),
		inputBorder:  s.RGBA(0, 0, 0, 0.05),
		// .toggle: --bg-element #f9f9f9, --border-light over white, the knob is
		// --text-primary at 0.8 (27*0.8 + 249*0.2 ≈ 71).
		swTrack:    s.RGBA(249, 249, 249, 1),
		swBorder:   s.RGBA(239, 239, 239, 1),
		swKnob:     s.RGBA(71, 71, 71, 1),
		notice:     blend(s.RGBA(0, 103, 192, 1), s.RGBA(255, 255, 255, 1), 0.08),
		noticeText: s.RGBA(0, 74, 138, 1),
	}
}

// blend returns fg over bg at alpha. mygo draws translucent container
// backgrounds as near-white on some surfaces, so every translucent colour from
// the CSS is pre-composited here instead.
func blend(fg, bg s.Color, alpha float32) s.Color {
	mix := func(a, b uint8) uint8 {
		return uint8(float32(a)*alpha + float32(b)*(1-alpha) + 0.5)
	}
	return s.RGBA(mix(fg.R, bg.R), mix(fg.G, bg.G), mix(fg.B, bg.B), 1)
}

// tagColor ports getTagColor from src/shared/lib/utils.ts:
// hash each UTF-16 unit into a 32-bit int, then hsla(hue, 55%, 55%, 0.75).
// The translucent result is composited onto the card background.
func tagColor(tag string, bg s.Color) s.Color {
	var hash int32
	for _, u := range utf16Units(tag) {
		hash = int32(u) + ((hash << 5) - hash)
	}
	hue := math.Abs(math.Mod(float64(hash)*137.508+float64(hash>>3), 360))
	r, g, b := hsl(hue, 0.55, 0.55)
	return blend(s.RGBA(r, g, b, 1), bg, 0.75)
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r > 0xFFFF {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
		} else {
			out = append(out, uint16(r))
		}
	}
	return out
}

// hsl converts HSL (h in degrees, s/l in 0..1) to 8-bit RGB.
func hsl(h, s, l float64) (uint8, uint8, uint8) {
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch {
	case h < 60:
		r, g, b = c, x, 0
	case h < 120:
		r, g, b = x, c, 0
	case h < 180:
		r, g, b = 0, c, x
	case h < 240:
		r, g, b = 0, x, c
	case h < 300:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return uint8((r + m) * 255), uint8((g + m) * 255), uint8((b + m) * 255)
}
