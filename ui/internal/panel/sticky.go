package panel

import (
	"log"
	"time"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// Stickies 管理桌面便签：每张便签一个 mygo 窗口，内容可编辑，位置写回引擎。
type Stickies struct {
	send  func(proto.Msg) error
	wins  map[int64]*mygo.Window
	data  map[int64]proto.Sticky
	edits map[int64]string
	text  map[int64]*ui.Signal[string]
	top   map[int64]*ui.Signal[bool]
}

func NewStickies(send func(proto.Msg) error) *Stickies {
	return &Stickies{
		send:  send,
		wins:  map[int64]*mygo.Window{},
		data:  map[int64]proto.Sticky{},
		edits: map[int64]string{},
		text:  map[int64]*ui.Signal[string]{},
		top:   map[int64]*ui.Signal[bool]{},
	}
}

// Open 显示一张便签；已经开着就把它提到前面。
func (s *Stickies) Open(st proto.Sticky) {
	if w, ok := s.wins[st.ID]; ok {
		w.Show()
		w.Focus()
		return
	}
	s.data[st.ID] = st
	s.edits[st.ID] = st.Content
	text := ui.NewSignal(st.Content)
	top := ui.NewSignal(st.Top)
	s.text[st.ID] = text
	s.top[st.ID] = top
	// 编辑即保存到本地副本，400ms 防抖后再写回引擎。
	ui.WatchFunc(text.Get, func(v, _ string) {
		s.edits[st.ID] = v
		time.AfterFunc(400*time.Millisecond, func() {
			mygo.RunOnMain(func() { s.Save(st.ID) })
		})
	}, nil)

	id := st.ID
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:        "WinPaste 便签",
		Width:        max(st.W, 220),
		Height:       max(st.H, 180),
		Frameless:    true,
		CornerRadius: 8,
		Content:      ui.View(func() { s.view(id) }),
	})
	if st.X != 0 || st.Y != 0 {
		w.SetPosition(st.X, st.Y)
	}
	w.SetAlwaysOnTop(st.Top)
	s.wins[id] = w

	// 拖动后把位置写回引擎，下次启动还在原处。
	w.OnMove(func() {
		if win, ok := s.wins[id]; ok {
			x, y := win.Position()
			_ = s.send(proto.Msg{T: "sticky_move", ID: id, X: x, Y: y})
		}
	})
	// 调整大小同样写回（原版的 update_sticky_size）。
	w.OnResize(func() {
		if win, ok := s.wins[id]; ok {
			ww, hh := win.Size()
			_ = s.send(proto.Msg{T: "sticky_resize", ID: id, W: ww, H: hh})
		}
	})
	w.OnClose(func(e *mygo.CloseEvent) {
		if Quitting() {
			return
		}
		e.PreventDefault()
		s.Close(id)
	})
	w.Show()
	log.Printf("sticky: open %d", id)
}

// Close 关掉并删除一张便签（内容先保存）。
func (s *Stickies) Close(id int64) {
	s.Save(id)
	if w, ok := s.wins[id]; ok {
		delete(s.wins, id)
		// Destroy, not Close: Close fires OnClose, which calls back into
		// Close(id) and would send sticky_close twice for the same note.
		w.Destroy()
	}
	delete(s.data, id)
	delete(s.edits, id)
	delete(s.text, id)
	delete(s.top, id)
	_ = s.send(proto.Msg{T: "sticky_close", ID: id})
}

// Save 把编辑后的内容写回引擎。
func (s *Stickies) Save(id int64) {
	text, ok := s.edits[id]
	if !ok {
		return
	}
	if st, ok := s.data[id]; ok && st.Content != text {
		st.Content = text
		s.data[id] = st
		_ = s.send(proto.Msg{T: "sticky_edit", ID: id, Value: text})
	}
}

// CloseAll 退出前调用：保存所有便签内容。
func (s *Stickies) CloseAll() {
	for id := range s.wins {
		s.Save(id)
	}
}

func (s *Stickies) view(id int64) {
	st := s.data[id]
	text := s.text[id]
	top := s.top[id]

	// 便签纸：暖黄底、圆角、细边框，和原版的 sticky-window 一致。
	bg := sty.RGBA(255, 248, 197, 1)
	fg := sty.RGBA(74, 64, 32, 1)
	border := sty.RGBA(214, 190, 110, 1)

	root := ui.Column().Style(sty.Width(sty.Fill), sty.Height(sty.Fill), sty.Padding(10), sty.Gap(8),
		sty.Radius(8), sty.Background(bg), sty.BorderWidth(1), sty.BorderColor(border), sty.Font(fontStack))
	root.Children(func() {
		// 顶部整行是拖动把手：无边框窗口靠它移动（OnMove 再把位置写回引擎）。
		ui.Row().Style(sty.Gap(6), sty.Align(sty.Center)).DragWindow().Children(func() {
			ui.Icon(stickyIcon).Style(sty.FontSize(13), sty.TextColor(fg))
			ui.Text("便签").Style(sty.FontSize(11), sty.FontWeight(600), sty.TextColor(fg), sty.Grow(1))
			pin := ui.Row().Style(sty.Width(20), sty.Height(20), sty.Radius(4),
				sty.Align(sty.Center), sty.Justify(sty.Center), sty.Hover(sty.Background(border)), animateColors())
			hov := ui.NewSignal(false)
			pin.OnHover(hov.Set)
			pin.Children(func() {
				fluent.HoverIcon(pinIcon, iconMotion(pinIcon), hov.Get).Style(sty.FontSize(12), sty.TextColor(fg))
			})
			pin.OnClick(func() {
				v := !top.Peek()
				top.Set(v)
				if cur, ok := s.data[id]; ok {
					cur.Top = v
					s.data[id] = cur
				}
				if w, ok := s.wins[id]; ok {
					w.SetAlwaysOnTop(v)
				}
			})
		})

		if st.Kind == "image" || st.Kind == "gif" {
			if bmp := decodeDataURL(st.Content); bmp != nil {
				ui.ScrollView().Style(sty.Grow(1)).Children(func() {
					ui.Image(bmp).Fit(ui.Contain)
				})
			} else {
				ui.Text("图片便签").Style(sty.FontSize(12), sty.TextColor(fg))
			}
		} else {
			ui.TextArea(text).Style(sty.Grow(1), sty.Font(fontStack), sty.FontSize(12), sty.TextColor(fg))
		}
	})
}

// decodeDataURL 解 data:image/...;base64 内容为位图。
func decodeDataURL(s string) *ui.Bitmap {
	bmp, err := ui.DecodeBitmap(dataURLBytes(s))
	if err != nil {
		return nil
	}
	return bmp
}
