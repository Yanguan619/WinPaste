package panel

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 富文本预览：原版把 HTML 渲染成快照图，mygo 没有 HTML 引擎，所以这里把常见的
// 富文本标签直接翻成 mygo 的文本样式段（粗体/斜体/下划线/删除线/颜色/标题字号），
// 视觉上保留原格式，而不是退化成一行纯文本。

type textStyle struct {
	weight    int
	italic    bool
	underline bool
	strike    bool
	color     style.Color
	size      float32
	bg        style.Color
	hasColor  bool
	hasBg     bool
}

func defaultStyle(base style.Color, size float32) textStyle {
	return textStyle{weight: 400, color: base, size: size}
}

// styledText is one run of text with the look it was written in.
type styledText struct {
	Text  string
	Style textStyle
}

func (st textStyle) attrs() []style.Attr {
	attrs := []style.Attr{
		style.FontSize(st.size),
		style.FontWeight(style.Weight(st.weight)),
		style.TextColor(st.color),
	}
	if st.italic {
		attrs = append(attrs, style.Italic(true))
	}
	if st.underline {
		attrs = append(attrs, style.Underline(true))
	}
	if st.strike {
		attrs = append(attrs, style.Strikethrough(true))
	}
	if st.hasBg {
		attrs = append(attrs, style.Background(st.bg), style.Radius(3))
	}
	return attrs
}

// htmlToText 把 HTML 转成带样式的文本段。支持的是剪贴板里实际会出现的
// 那些标签（Word/浏览器复制出来的），不是完整的 HTML5。
func htmlToText(src string, base style.Color, baseSize float32) []styledText {
	var spans []styledText
	stack := []textStyle{defaultStyle(base, baseSize)}
	var text strings.Builder

	flush := func() {
		if text.Len() == 0 {
			return
		}
		st := stack[len(stack)-1]
		if t := decodeEntities(text.String()); t != "" {
			spans = append(spans, styledText{Text: t, Style: st})
		}
		text.Reset()
	}
	newline := func() {
		flush()
		if len(spans) > 0 && !strings.HasSuffix(spans[len(spans)-1].Text, "\n") {
			spans = append(spans, styledText{Text: "\n", Style: defaultStyle(base, baseSize)})
		}
	}

	i := 0
	for i < len(src) {
		if src[i] != '<' {
			text.WriteByte(src[i])
			i++
			continue
		}
		end := strings.IndexByte(src[i:], '>')
		if end < 0 {
			break
		}
		tag := src[i+1 : i+end]
		i += end + 1
		flush()

		closing := strings.HasPrefix(tag, "/")
		tag = strings.TrimPrefix(tag, "/")
		// 去掉属性，拿标签名
		name := tag
		if k := strings.IndexAny(name, " \t\r\n"); k >= 0 {
			name = name[:k]
		}
		name = strings.ToLower(strings.TrimSpace(name))

		if closing {
			if len(stack) > 1 && affectsStyle(name) {
				stack = stack[:len(stack)-1]
			}
			if name == "p" || name == "div" || name == "li" {
				newline()
			}
			continue
		}

		switch name {
		case "br":
			newline()
			continue
		case "p", "div", "li":
			newline()
			continue
		case "img":
			// 图片不进文本流，原版图是单独的快照。
			continue
		case "script", "style":
			// 丢掉整个内容
			lower := strings.ToLower(src[i:])
			if k := strings.Index(lower, "</"+name); k >= 0 {
				if e := strings.IndexByte(lower[k:], '>'); e >= 0 {
					i += k + e + 1
				}
			}
			continue
		}

		if !affectsStyle(name) {
			continue
		}
		st := stack[len(stack)-1] // 继承
		switch name {
		case "b", "strong":
			st.weight = 700
		case "i", "em", "cite", "var":
			st.italic = true
		case "u", "ins":
			st.underline = true
		case "s", "strike", "del":
			st.strike = true
		case "code", "tt", "kbd", "samp":
			st.bg = style.RGBA(128, 128, 128, 0.18)
			st.hasBg = true
		case "h1":
			st.size = baseSize * 1.6
			st.weight = 700
		case "h2":
			st.size = baseSize * 1.4
			st.weight = 700
		case "h3", "h4", "h5", "h6":
			st.size = baseSize * 1.2
			st.weight = 700
		}
		// 内联样式与 font 标签的颜色
		attrs := strings.ToLower(tag)
		if c, ok := attrValue(attrs, "color"); ok {
			if col, ok := parseColor(c); ok {
				st.color = col
				st.hasColor = true
			}
		}
		if css, ok := attrValue(attrs, "style"); ok {
			applyCSS(&st, css)
		}
		stack = append(stack, st)
	}
	flush()
	return spans
}

// htmlToSpans 把 HTML 转成 mygo 的 Span 序列。
func htmlToSpans(src string, base style.Color, baseSize float32) []ui.Span {
	styled := htmlToText(src, base, baseSize)
	out := make([]ui.Span, 0, len(styled))
	for _, t := range styled {
		out = append(out, ui.Span{Text: t.Text, Style: style.Of(t.Style.attrs()...)})
	}
	return out
}

func affectsStyle(name string) bool {
	switch name {
	case "b", "strong", "i", "em", "cite", "var", "u", "ins", "s", "strike", "del",
		"code", "tt", "kbd", "samp", "font", "span", "h1", "h2", "h3", "h4", "h5", "h6":
		return true
	}
	return false
}

// attrValue 取标签里的属性值（引号可有可无）。
func attrValue(tag, key string) (string, bool) {
	for _, k := range []string{key + `="`, key + `='`, key + "="} {
		if i := strings.Index(tag, k); i >= 0 {
			rest := tag[i+len(k):]
			if strings.HasSuffix(k, `"`) || strings.HasSuffix(k, "'") {
				q := k[len(k)-1]
				if j := strings.IndexByte(rest, q); j >= 0 {
					return rest[:j], true
				}
				return "", false
			}
			if j := strings.IndexAny(rest, " \t"); j >= 0 {
				return rest[:j], true
			}
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

func applyCSS(st *textStyle, css string) {
	for _, decl := range strings.Split(css, ";") {
		kv := strings.SplitN(decl, ":", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		v := strings.TrimSpace(kv[1])
		switch k {
		case "color":
			if c, ok := parseColor(v); ok {
				st.color = c
				st.hasColor = true
			}
		case "background", "background-color":
			if c, ok := parseColor(v); ok {
				st.bg = c
				st.hasBg = true
			}
		case "font-weight":
			if v == "bold" || v == "bolder" {
				st.weight = 700
			} else if n, err := strconv.Atoi(v); err == nil {
				st.weight = n
			}
		case "font-style":
			st.italic = strings.Contains(v, "italic") || strings.Contains(v, "oblique")
		case "text-decoration", "text-decoration-line":
			if strings.Contains(v, "underline") {
				st.underline = true
			}
			if strings.Contains(v, "line-through") {
				st.strike = true
			}
		case "font-size":
			if n, err := strconv.ParseFloat(strings.TrimSuffix(v, "px"), 32); err == nil && n > 0 {
				st.size = float32(n)
			}
		}
	}
}

// hexColor 解析 #rgb / #rrggbb / #rrggbbaa。
func hexColor(s string) (style.Color, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 && len(s) != 8 {
		return style.Color{}, false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return style.Color{}, false
	}
	if len(s) == 8 {
		return style.RGBA(uint8(n>>24), uint8(n>>16), uint8(n>>8), float32(n&0xff)/255), true
	}
	return style.RGBA(uint8(n>>16), uint8(n>>8), uint8(n), 1), true
}

// parseColor 支持 #rgb/#rrggbb、rgb()/rgba() 和几个常用颜色名。
func parseColor(s string) (style.Color, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return style.Color{}, false
	}
	if strings.HasPrefix(s, "#") {
		return hexColor(s)
	}
	if strings.HasPrefix(s, "rgb") {
		if i := strings.IndexByte(s, '('); i >= 0 {
			if j := strings.IndexByte(s[i:], ')'); j >= 0 {
				parts := strings.Split(s[i+1:i+j], ",")
				if len(parts) >= 3 {
					var v [3]int
					ok := true
					for k := 0; k < 3; k++ {
						n, err := strconv.Atoi(strings.TrimSpace(parts[k]))
						if err != nil {
							ok = false
							break
						}
						v[k] = n
					}
					if ok {
						return style.RGBA(uint8(v[0]), uint8(v[1]), uint8(v[2]), 1), true
					}
				}
			}
		}
	}
	switch s {
	case "red":
		return style.RGBA(255, 0, 0, 1), true
	case "green":
		return style.RGBA(0, 128, 0, 1), true
	case "blue":
		return style.RGBA(0, 0, 255, 1), true
	case "yellow":
		return style.RGBA(255, 255, 0, 1), true
	case "orange":
		return style.RGBA(255, 165, 0, 1), true
	case "purple":
		return style.RGBA(128, 0, 128, 1), true
	case "gray", "grey":
		return style.RGBA(128, 128, 128, 1), true
	case "black":
		return style.RGBA(0, 0, 0, 1), true
	case "white":
		return style.RGBA(255, 255, 255, 1), true
	}
	return style.Color{}, false
}

// decodeEntities 处理 HTML 文本里的实体。
func decodeEntities(s string) string {
	r := strings.NewReplacer(
		"&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">",
		"&quot;", `"`, "&#39;", "'", "&apos;", "'", "&ldquo;", "“",
		"&rdquo;", "”", "&hellip;", "…", "&mdash;", "—", "&ndash;", "–",
	)
	return r.Replace(s)
}
