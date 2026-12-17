package panel

import (
	"testing"

	"github.com/egoist/mygo/style"
)

func TestHTMLToSpansKeepsFormatting(t *testing.T) {
	base := style.RGBA(0, 0, 0, 1)
	spans := htmlToText(`<p>普通<b>粗体</b>和<i>斜体</i></p><p><span style="color:#ff0000">红色</span></p>`, base, 13)

	var bold, italic, red bool
	for _, s := range spans {
		switch s.Text {
		case "粗体":
			bold = s.Style.weight == 700
		case "斜体":
			italic = s.Style.italic
		case "红色":
			red = s.Style.color.R == 255 && s.Style.color.G == 0 && s.Style.color.B == 0
		}
	}
	if !bold || !italic || !red {
		t.Fatalf("formatting lost: bold=%v italic=%v red=%v\nspans=%+v", bold, italic, red, spans)
	}
}

func TestHTMLToSpansDecodesEntitiesAndBreaks(t *testing.T) {
	base := style.RGBA(0, 0, 0, 1)
	spans := htmlToSpans(`a &amp; b<br>c &lt; d`, base, 13)
	var all string
	for _, s := range spans {
		all += s.Text
	}
	if all != "a & b\nc < d" {
		t.Fatalf("got %q", all)
	}
}

func TestHTMLToSpansDropsScripts(t *testing.T) {
	base := style.RGBA(0, 0, 0, 1)
	spans := htmlToSpans(`<style>body{color:red}</style><script>alert(1)</script>正文`, base, 13)
	if len(spans) != 1 || spans[0].Text != "正文" {
		t.Fatalf("got %+v", spans)
	}
}
