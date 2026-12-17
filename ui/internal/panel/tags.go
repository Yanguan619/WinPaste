package panel

import (
	"sort"
	"strconv"
	"strings"
	"time"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// tagsView ports TagManager.tsx: a wrapping row of tag chips, a small toolbar
// and the selected tag's entries.
func (p *Panel) tagsView(pal palette) {
	ui.Column().Style(s.Grow(1), s.Padding(10), s.Gap(10), s.Overflow(s.ClipY)).Children(func() {
		ui.DynamicOn(func() string {
			return strconv.Itoa(p.tagsVer.Get()) + "|" + p.tagSel + "|" +
				strconv.FormatBool(p.tagGrid)
		}, func(string) {
			p.tagChips(pal)
			p.tagContent(pal)
		})
	})
}

func (p *Panel) tagChips(pal palette) {
	names := p.tagNames()
	card := ui.Column().Style(s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.panelBorder),
		s.Radius(8), s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.4)}), s.Padding(6, 10))
	card.Children(func() {
		q := strings.TrimSpace(p.tagQuerySig.Peek())
		if len(names) == 0 && q == "" {
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
				ui.Text("暂无标签").Style(s.FontSize(11), s.TextColor(pal.muted))
			})
			return
		}
		ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Children(func() {
			ui.Row().Style(s.Gap(6)).Children(func() {
				for _, name := range names {
					p.tagChip(pal, name)
				}
				// 搜索无结果时给出虚线「创建 …」入口（原版 create-hint）。
				if q != "" && len(names) == 0 {
					p.tagCreateHint(pal, q)
				}
			})
		})
	})
}

func (p *Panel) tagChip(pal palette, name string) {
	active := p.tagSel == name
	renaming := p.renamingTag == name
	col := tagColor(name, pal.card)
	if hex := p.tagColors[name]; hex != "" {
		col = s.Hex(hex)
	}

	chip := ui.Row().Style(s.Height(30), s.Padding(0, 10), s.Gap(6), s.Radius(15), s.Align(s.Center),
		s.BorderWidth(1), s.NoShrink(true), animateColors(),
		s.Dynamic(func() s.Attr {
			if active {
				return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
			}
			return s.Of(s.Background(pal.element),
				s.BorderColor(pal.border),
				s.Hover(s.Background(pal.element),
					s.BorderColor(blend(pal.accent, pal.card, 0.2))))
		})).Group()

	dotCol := col
	chip.Children(func() {
		dot := ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(dotCol))
		dot.OnClick(func() {
			if !renaming {
				p.cycleTagColor(name)
			}
		})
		if renaming {
			in := ui.TextInput(p.renameSig)
			in.OnSubmit(func() { p.commitRename(name) })
			in.Label("重命名标签").
				Style(s.Width(90), s.Height(22), s.FontSize(12), s.Padding(0, 4)).
				AutoFocus()
		} else {
			txt := s.RGBA(255, 255, 255, 1)
			if !active {
				txt = pal.text
			}
			ui.Text(name).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(txt), s.SingleLine(true))
		}
		if active && !renaming {
			white := s.RGBA(255, 255, 255, 0.85)
			p.tagChipAction(editIcon, white, func() {
				p.renamingTag = name
				p.renameSig.Set(name)
				p.tagsVer.Update(func(v int) int { return v + 1 })
			})
			p.tagChipAction(trashIcon, white, func() {
				p.tagDeleteSig.Set(name)
				p.tagDeleteOpen.Set(true)
			})
		}
		// 非激活标签的悬停操作：原版 .tag-hover-actions 只在 hover / active 时显现。
		if !active && !renaming {
			actions := ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Opacity(0),
				s.GroupHover(s.Opacity(1)))
			actions.Children(func() {
				p.tagChipAction(editIcon, pal.muted, func() {
					p.renamingTag = name
					p.renameSig.Set(name)
					p.tagsVer.Update(func(v int) int { return v + 1 })
				})
				p.tagChipAction(trashIcon, pal.muted, func() {
					p.tagDeleteSig.Set(name)
					p.tagDeleteOpen.Set(true)
				})
			})
		}
		badgeBg, badgeTx := s.RGBA(0, 0, 0, 0.05), pal.muted
		badgeBg = blend(s.RGBA(0, 103, 192, 1), pal.card, 0.08)
		if active {
			badgeBg, badgeTx = s.RGBA(255, 255, 255, 0.24), s.RGBA(255, 255, 255, 1)
		}
		badge := ui.Row().Style(s.MinWidth(18), s.Height(16), s.Padding(0, 4), s.Radius(8),
			s.Background(badgeBg), s.Align(s.Center), s.Justify(s.Center))
		badge.Children(func() {
			ui.Text(strconv.Itoa(p.tagsInfo[name])).
				Style(s.FontSize(10), s.FontWeight(700), s.TextColor(badgeTx), s.SingleLine(true))
		})
	})

	chip.OnClick(func() {
		if !renaming {
			p.selectTag(name)
		}
	})
}

// tagCreateHint is the dashed "创建 …" chip shown when the search matches no tag.
func (p *Panel) tagCreateHint(pal palette, name string) {
	chip := ui.Row().Style(s.Height(28), s.Padding(0, 10), s.Gap(6), s.Radius(14),
		s.Align(s.Center), s.BorderWidth(1), s.BorderColor(pal.border), s.NoShrink(true),
		s.Background(blend(s.RGBA(0, 0, 0, 1), pal.card, 0.02)), animateColors(),
		s.Hover(s.Background(blend(s.RGBA(0, 0, 0, 1), pal.card, 0.05)),
			s.BorderColor(blend(pal.accent, pal.card, 0.2))))
	chip.Children(func() {
		ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.BorderWidth(1),
			s.BorderColor(pal.muted))
		ui.Text("创建 \""+name+"\"...").Style(s.FontSize(12), s.FontWeight(500),
			s.TextColor(pal.muted), s.SingleLine(true))
		ui.Icon(plusIcon).Style(s.FontSize(10), s.TextColor(pal.muted))
	})
	chip.OnClick(func() {
		_ = p.send(proto.Msg{T: "tag_create", Q: name})
		p.tagQuerySig.Set("")
	})
}

func (p *Panel) tagChipAction(icon *ui.SVG, col s.Color, fn func()) {
	btn := ui.Box().Style(s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.RGBA(255, 255, 255, 0.18)), s.Radius(3)),
		animateColors())
	hov := ui.NewSignal(false)
	btn.OnHover(hov.Set)
	btn.Children(func() {
		fluent.HoverIcon(icon, iconMotion(icon), hov.Get).Style(s.FontSize(11), s.TextColor(col))
	})
	btn.OnClick(fn)
}

// tagContent is the one big card under the chips: toolbar row, divider, then
// the selected tag's entries (.tag-content in TagManager.css).
func (p *Panel) tagContent(pal palette) {
	card := ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Background(pal.card),
		s.BorderWidth(1), s.BorderColor(pal.panelBorder), s.Radius(8),
		s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.4)}), s.Overflow(s.ClipY))
	card.Children(func() {
		ui.Row().Style(s.Padding(6, 12), s.MinHeight(40), s.Gap(8), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.panelDivider)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Grow(1), s.MinWidth(0),
				s.Overflow(s.ClipX)).Children(func() {
				p.tagToolbarLeft(pal)
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				p.tagToolbarRight(pal)
			})
		})
		ui.ScrollView().Style(s.Grow(1), s.Padding(8), s.Overflow(s.Scroll)).Children(func() {
			p.tagItemsBody(pal)
		})
	})
}

func (p *Panel) tagToolbarLeft(pal palette) {
	if p.tagSel != "" {
		pill := ui.Row().Style(s.Padding(4, 8), s.Radius(14), s.Gap(4), s.Align(s.Center),
			s.Background(blend(pal.accent, pal.card, 0.08)))
		pill.Children(func() {
			ui.Text("#").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(pal.accent))
			ui.Text(p.tagSel).
				Style(s.FontSize(12), s.FontWeight(600), s.TextColor(pal.text), s.SingleLine(true))
		})
		ui.Box().Style(s.Width(1), s.Height(16), s.Background(pal.panelDivider))
	}
	ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
		p.tagToolBtn(pal, clockIcon, p.tagSort != "count", func() {
			p.tagSort = "time"
			p.tagsVer.Update(func(v int) int { return v + 1 })
		})
		p.tagToolBtn(pal, pointerIcon, p.tagSort == "count", func() {
			p.tagSort = "count"
			p.tagsVer.Update(func(v int) int { return v + 1 })
		})
	})
}

func (p *Panel) tagToolbarRight(pal palette) {
	if p.tagSel != "" {
		p.tagToolBtn(pal, plusIcon, false, func() {
			p.newItemSig.Set("")
			p.createItemSig.Set(true)
			p.createItemOpen.Set(true)
		})
	}
	toggle := ui.Row().Style(s.Padding(2), s.Gap(2), s.Radius(6), s.BorderWidth(1),
		s.BorderColor(pal.inputBorder), s.Background(pal.inputBg), s.Align(s.Center),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, 0.03)}))
	toggle.Children(func() {
		p.tagToggleBtn(pal, listIcon, !p.tagGrid, func() {
			p.tagGrid = false
			p.tagsVer.Update(func(v int) int { return v + 1 })
		})
		p.tagToggleBtn(pal, gridIcon, p.tagGrid, func() {
			p.tagGrid = true
			p.tagsVer.Update(func(v int) int { return v + 1 })
		})
	})
}

func (p *Panel) tagToolBtn(pal palette, icon *ui.SVG, active bool, fn func()) {
	p.tagIconBtn(pal, icon, active, 26, func() s.Attr {
		if active {
			return s.Of(s.Background(pal.accent), s.BorderWidth(1), s.BorderColor(pal.accent))
		}
		return s.Of(s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.buttonBorder),
			s.Hover(s.Background(pal.cardHover)))
	}, fn)
}

func (p *Panel) tagToggleBtn(pal palette, icon *ui.SVG, active bool, fn func()) {
	p.tagIconBtn(pal, icon, active, 24, func() s.Attr {
		if active {
			return s.Of(s.Background(pal.accent), s.BorderWidth(1), s.BorderColor(pal.accent))
		}
		return s.Of(s.Background(pal.chip), s.BorderWidth(1), s.BorderColor(pal.buttonBorder))
	}, fn)
}

func (p *Panel) tagIconBtn(pal palette, icon *ui.SVG, active bool, size float32, style func() s.Attr, fn func()) {
	btn := ui.Box().Style(s.Width(size), s.Height(size), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), animateColors(), s.Dynamic(style))
	hov := ui.NewSignal(false)
	btn.OnHover(hov.Set)
	btn.Children(func() {
		col := pal.text
		if active {
			if p.dark {
				col = s.RGBA(0, 0, 0, 1)
			} else {
				col = s.RGBA(255, 255, 255, 1)
			}
		}
		fluent.HoverIcon(icon, iconMotion(icon), hov.Get).Style(s.FontSize(14), s.TextColor(col))
	})
	btn.OnClick(fn)
}

func (p *Panel) tagItemsBody(pal palette) {
	if p.tagSel == "" {
		p.tagEmpty(pal, "选择左侧标签开始管理")
		return
	}
	items := p.sortedTagItems()
	if len(items) == 0 {
		p.tagEmpty(pal, "没有条目")
		return
	}
	if p.tagGrid {
		ui.Row().Style(s.Gap(8), s.Wrap(true), s.Align(s.Start)).Children(func() {
			for _, it := range items {
				p.tagItemCard(pal, it, true)
			}
		})
		return
	}
	ui.Column().Style(s.Gap(6)).Children(func() {
		for _, it := range items {
			p.tagItemCard(pal, it, false)
		}
	})
}

func (p *Panel) tagEmpty(pal palette, text string) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(16, 0), s.Justify(s.Center)).Children(func() {
		ui.Text(text).Style(s.FontSize(13), s.TextColor(pal.muted))
	})
}

// tagItemCard ports TagManager.tsx's .themed-card: action row, body/media,
// divider and the date + use-count footer.
func (p *Panel) tagItemCard(pal palette, it proto.Item, grid bool) {
	card := ui.Column().Style(s.Padding(8), s.Radius(8), s.Background(pal.card),
		s.BorderWidth(1), s.BorderColor(pal.panelBorder), s.Cursor(s.CursorPointer),
		s.Shadow(s.BoxShadow{Y: 2, Blur: 4, Color: s.RGBA(0, 0, 0, 0.04)}),
		s.Hover(s.Background(pal.cardHover), s.BorderColor(blend(pal.accent, pal.card, 0.2))),
		animateColors())
	if grid {
		card.Style(s.Width(150), s.MinHeight(100))
	} else {
		card.Style(s.Width(s.Fill), s.MinHeight(80))
	}

	card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Gap(4), s.Margin(0, 0, 4, 0)).Children(func() {
			ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
				if it.Type == "text" || it.Type == "code" {
					p.tagCardBtn(pal, editIcon, false, func() {
						p.editTextSig.Set(itemContent(it))
						p.editItemSig.Set(it.ID)
						p.editItemOpen.Set(true)
					})
				}
				p.tagCardBtn(pal, externalIcon, false, func() {
					_ = p.send(proto.Msg{T: proto.TOpen, ID: it.ID})
				})
			})
			p.tagCardBtn(pal, xIcon, true, func() {
				p.confirmDeleteItem(it.ID)
			})
		})

		if it.Type == "image" || it.Type == "gif" {
			media := ui.Box().Style(s.Width(s.Fill), s.MinHeight(60), s.Grow(1),
				s.Align(s.Center), s.Justify(s.Center), s.Background(pal.inputBg), s.Radius(4))
			media.Children(func() {
				if bmp := p.thumb(it); bmp != nil {
					bw, bh := bmp.Size()
					maxW := float32(134)
					if !grid {
						maxW = p.tagContentWidth()
					}
					h := float32(bh)
					if h > 90 {
						h = 90
					}
					w := h * float32(bw) / float32(max(bh, 1))
					if w > maxW {
						w = maxW
						h = w * float32(bh) / float32(max(bw, 1))
					}
					ui.Image(bmp).Fit(ui.Contain).Style(s.Width(w), s.Height(h))
				} else {
					ui.Icon(imageIcon).Style(s.FontSize(18), s.TextColor(pal.faint))
				}
			})
		} else {
			lines := 3
			if !grid {
				lines = 2
			}
			ui.Text(previewOf(it)).Style(s.Grow(1), s.MinHeight(0), s.FontSize(11),
				s.FontWeight(500), s.FixedLineHeight(16), s.MaxLines(lines), s.TextColor(pal.text))
		}

		ui.Box().Style(s.Height(1), s.Margin(6, 0, 4, 0), s.Background(pal.panelDivider))
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Gap(4)).Children(func() {
			ui.Text(time.UnixMilli(it.Time).Format("2006-01-02")).
				Style(s.FontSize(10), s.FontWeight(600), s.TextColor(pal.muted), s.SingleLine(true))
			ui.Row().Style(s.Gap(3), s.Align(s.Center)).Children(func() {
				ui.Icon(pointerIcon).Style(s.FontSize(8), s.TextColor(pal.muted))
				ui.Text(strconv.Itoa(it.UseCount)).
					Style(s.FontSize(10), s.FontWeight(600), s.TextColor(pal.muted))
			})
		})
	})

	card.OnClick(func() { p.pasteItem(it, "plain") })
}

func (p *Panel) tagCardBtn(pal palette, icon *ui.SVG, danger bool, fn func()) {
	btn := ui.Row().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center),
		s.Justify(s.Center), s.Cursor(s.CursorPointer), s.Opacity(0.8),
		s.BorderWidth(1), s.BorderColor(pal.buttonBorder), animateColors())
	hover := s.Hover(s.Background(pal.inputBg), s.BorderColor(pal.buttonBorder),
		s.Opacity(1))
	col := pal.muted
	if danger {
		hover = s.Hover(s.Background(pal.inputBg), s.BorderColor(pal.buttonBorder),
			s.Opacity(1), s.TextColor(s.RGBA(255, 77, 79, 1)))
	}
	btn.Style(hover)
	hov := ui.NewSignal(false)
	btn.OnHover(hov.Set)
	btn.Children(func() {
		fluent.HoverIcon(icon, iconMotion(icon), hov.Get).Style(s.FontSize(10), s.TextColor(col))
	})
	btn.OnClick(fn)
}

// tagContentWidth is the card body width inside the tag panel.
func (p *Panel) tagContentWidth() float32 {
	w := float32(p.widthSig.Peek())
	if w <= 0 {
		w = width
	}
	return w - 10*2 - 12*2 - 8*2 - 2
}

// itemContent is the text shown in the edit dialog; the engine sends the full
// text for text/code entries where it can.
func itemContent(it proto.Item) string {
	if it.Content != "" {
		return it.Content
	}
	return previewOf(it)
}

func previewOf(it proto.Item) string {
	if it.Preview != "" {
		return it.Preview
	}
	if it.Path != "" {
		return it.Path
	}
	return it.Type
}

func (p *Panel) deleteTagItem(id int64) {
	_ = p.send(proto.Msg{T: proto.TDelete, ID: id})
	kept := make([]proto.Item, 0, len(p.tagItems))
	for _, it := range p.tagItems {
		if it.ID != id {
			kept = append(kept, it)
		}
	}
	p.tagItems = kept
	p.tagItemsSig.Set(kept)
	p.tagsVer.Update(func(v int) int { return v + 1 })
}

func (p *Panel) sortedTagItems() []proto.Item {
	items := append([]proto.Item(nil), p.tagItems...)
	switch p.tagSort {
	case "count":
		sort.SliceStable(items, func(i, j int) bool { return items[i].UseCount > items[j].UseCount })
	default:
		sort.SliceStable(items, func(i, j int) bool { return items[i].Time > items[j].Time })
	}
	return items
}

func (p *Panel) tagNames() []string {
	q := strings.ToLower(strings.TrimSpace(p.tagQuerySig.Peek()))
	out := make([]string, 0, len(p.tagsInfo))
	for name := range p.tagsInfo {
		if q == "" || strings.Contains(strings.ToLower(name), q) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// selectTag switches the items panel and asks the engine for that tag's list.
func (p *Panel) selectTag(name string) {
	p.tagSel = name
	p.tagItems = nil
	p.tagItemsSig.Set(nil)
	p.tagsVer.Update(func(v int) int { return v + 1 })
	_ = p.send(proto.Msg{T: "get_tag_items", Q: name})
}

// commitRename 提交重命名；空名字或与原名相同就只退出编辑。
func (p *Panel) commitRename(old string) {
	newName := strings.TrimSpace(p.renameSig.Peek())
	p.renamingTag = ""
	p.tagsVer.Update(func(v int) int { return v + 1 })
	if newName == "" || newName == old {
		return
	}
	if p.tagSel == old {
		p.tagSel = newName
	}
	_ = p.send(proto.Msg{T: "tag_rename", Q: old, Value: newName})
}

// cycleTagColor 在一组预设色之间轮换，再点回自动色。
func (p *Panel) cycleTagColor(name string) {
	presets := []string{"", "#f97316", "#22c55e", "#3b82f6", "#a855f7", "#ec4899"}
	cur := p.tagColors[name]
	next := presets[0]
	for i, c := range presets {
		if c == cur {
			next = presets[(i+1)%len(presets)]
			break
		}
	}
	_ = p.send(proto.Msg{T: "tag_color", Q: name, Value: next})
}

// SetTagItems stores the engine's snapshot for the selected tag.
func (p *Panel) SetTagItems(items []proto.Item) {
	p.tagItems = items
	p.tagItemsSig.Set(items)
	p.tagsVer.Update(func(v int) int { return v + 1 })
}

// SetTagGrid switches the tag entry list to the tile layout; the demo uses it
// to render both layouts offscreen.
func (p *Panel) SetTagGrid(grid bool) {
	p.tagGrid = grid
	p.tagsVer.Update(func(v int) int { return v + 1 })
}

// OpenTagDialog opens one of the tag-page dialogs by kind; the offscreen demo
// uses it to render each dialog for visual checks.
func (p *Panel) OpenTagDialog(kind, value string) {
	switch kind {
	case "tag-delete":
		p.tagDeleteSig.Set(value)
		p.tagDeleteOpen.Set(true)
	case "item-delete":
		p.itemDeleteSig.Set(1)
		p.itemDeleteOpen.Set(true)
	case "edit":
		p.editTextSig.Set(value)
		p.editItemSig.Set(1)
		p.editItemOpen.Set(true)
	case "create":
		p.newItemSig.Set(value)
		p.createItemSig.Set(true)
		p.createItemOpen.Set(true)
	}
}

// SetTags 接收引擎推来的标签快照。
func (p *Panel) SetTags(info map[string]int, colors map[string]string) {
	p.tagsInfo = info
	p.tagColors = colors
	p.tagsSig.Set(info)
	p.tagColorsSig.Set(colors)
	// 原版默认选中第一个标签，正文直接显示它的条目。
	if p.mode == "tags" {
		if _, ok := info[p.tagSel]; !ok {
			p.tagSel = ""
			if names := p.tagNames(); len(names) > 0 {
				p.selectTag(names[0])
			}
		}
	}
	p.tagsVer.Update(func(v int) int { return v + 1 })
}

// OpenTags 切到标签管理视图。
func (p *Panel) OpenTags() {
	p.setMode("tags")
	p.tagQuerySig.Set("")
	p.renamingTag = ""
	p.renameSig.Set("")
	if _, ok := p.tagsInfo[p.tagSel]; !ok {
		p.tagSel = ""
	}
	p.tagsVer.Update(func(v int) int { return v + 1 })
	_ = p.send(proto.Msg{T: "get_tags"})
	if p.tagSel == "" {
		if names := p.tagNames(); len(names) > 0 {
			p.selectTag(names[0])
			return
		}
	}
	if p.tagSel != "" {
		_ = p.send(proto.Msg{T: "get_tag_items", Q: p.tagSel})
	}
}

// tagModals ports the four dialogs of TagManager.tsx: delete tag, delete
// entry, edit entry and create entry. ui.Dialog gives the dimmed backdrop,
// outside-press/Escape close and focus trap the original modal overlay has.
func (p *Panel) tagModals(pal palette) {
	ui.Watch(p.tagDeleteOpen.Get, func(on, _ bool) {
		if !on {
			p.tagDeleteSig.Set("")
		}
	})
	ui.Watch(p.itemDeleteOpen.Get, func(on, _ bool) {
		if !on {
			p.itemDeleteSig.Set(0)
		}
	})
	ui.Watch(p.editItemOpen.Get, func(on, _ bool) {
		if !on {
			p.editItemSig.Set(0)
		}
	})
	ui.Watch(p.createItemOpen.Get, func(on, _ bool) {
		if !on {
			p.createItemSig.Set(false)
		}
	})

	fluent.DialogWith(p.tagDeleteOpen, p.tagDialogStyle(pal), func(ui.Element) {
		name := p.tagDeleteSig.Peek()
		p.tagDialogTitle(pal, "确定要删除此条目吗？")
		ui.Column().Style(s.Gap(2), s.Margin(8, 0, 16, 0)).Children(func() {
			ui.Text("确定要删除标签吗？该标签及其下的所有条目都将被永久删除。").
				Style(s.FontSize(12), s.TextColor(pal.muted), s.MaxLines(4))
			ui.Text(name).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(pal.text),
				s.Margin(8, 0, 0, 0), s.SingleLine(true))
		})
		p.tagDialogButtons(pal, "删除", func() {
			p.tagDeleteOpen.Set(false)
			p.tagDeleteSig.Set("")
			if name != "" {
				_ = p.send(proto.Msg{T: "tag_delete", Q: name})
			}
		})
	})

	fluent.DialogWith(p.itemDeleteOpen, p.tagDialogStyle(pal), func(ui.Element) {
		id := p.itemDeleteSig.Peek()
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween),
			s.Gap(8), s.Margin(0, 0, 10, 0)).Children(func() {
			ui.Text("确定要删除此条目吗？").Style(s.FontSize(14), s.FontWeight(600),
				s.TextColor(pal.text), s.MaxLines(2))
			fluent.CheckboxControl(p.deleteDontAsk, fluent.CheckboxOptions{Label: "不再提醒"})
		})
		ui.Text("确定要删除这条记录吗？").Style(s.FontSize(12), s.TextColor(pal.muted),
			s.Margin(8, 0, 16, 0), s.MaxLines(3))
		p.tagDialogButtons(pal, "删除", func() {
			p.deleteItemAfterConfirm(id, p.deleteDontAsk.Peek())
		})
	})

	fluent.DialogWith(p.editItemOpen, p.tagDialogStyle(pal), func(ui.Element) {
		id := p.editItemSig.Peek()
		p.tagDialogTitle(pal, "编辑条目内容")
		in := ui.TextArea(p.editTextSig)
		in.Style(s.Width(s.Fill), s.MinHeight(100), s.Margin(0, 0, 12, 0), s.Padding(8),
			s.FontSize(12), s.Background(pal.inputBg), s.BorderWidth(1),
			s.BorderColor(pal.inputBorder), s.Radius(4), s.TextColor(pal.text),
			animateColors(),
			s.Focused(s.BorderColor(pal.accent)))
		p.tagDialogButtons(pal, "保存", func() {
			text := p.editTextSig.Peek()
			p.editItemOpen.Set(false)
			if id != 0 && strings.TrimSpace(text) != "" {
				_ = p.send(proto.Msg{T: proto.TUpdateItem, ID: id, Q: text,
					Tags: []string{p.tagSel}})
			}
		})
	})

	fluent.DialogWith(p.createItemOpen, p.tagDialogStyle(pal), func(ui.Element) {
		p.tagDialogTitle(pal, "添加条目")
		in := ui.TextArea(p.newItemSig)
		in.Placeholder("在此处输入条目内容...")
		in.Style(s.Width(s.Fill), s.MinHeight(100), s.Margin(0, 0, 12, 0), s.Padding(8),
			s.FontSize(12), s.Background(pal.inputBg), s.BorderWidth(1),
			s.BorderColor(pal.inputBorder), s.Radius(4), s.TextColor(pal.text),
			animateColors(),
			s.Focused(s.BorderColor(pal.accent)))
		p.tagDialogButtons(pal, "确认", func() {
			text := p.newItemSig.Peek()
			p.createItemOpen.Set(false)
			p.createItemSig.Set(false)
			if strings.TrimSpace(text) != "" && p.tagSel != "" {
				_ = p.send(proto.Msg{T: proto.TAddManual, Q: text,
					Tags: []string{p.tagSel}})
			}
		})
	})
}

func (p *Panel) tagDialogStyle(pal palette) fluent.DialogStyle {
	w := float32(p.widthSig.Peek())
	if w <= 0 {
		w = width
	}
	if w > 360 {
		w = 360
	}
	return fluent.DialogStyle{
		Fill: pal.card, Border: pal.cardBorder, Shadow: s.RGBA(0, 0, 0, 0.2),
		ShadowY: 10, ShadowBlur: 30, Radius: 8, Padding: 16, Width: w,
	}
}

func (p *Panel) tagDialogTitle(pal palette, title string) {
	ui.Text(title).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pal.text),
		s.Margin(0, 0, 10, 0), s.MaxLines(2))
}

func (p *Panel) tagDialogButtons(pal palette, primary string, onPrimary func()) {
	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(6)).Children(func() {
		p.tagDialogButton(pal, "取消", false, func() {
			p.tagDeleteOpen.Set(false)
			p.itemDeleteOpen.Set(false)
			p.editItemOpen.Set(false)
			p.createItemOpen.Set(false)
			p.createItemSig.Set(false)
		})
		p.tagDialogButton(pal, primary, true, onPrimary)
	})
}

func (p *Panel) tagDialogButton(pal palette, label string, primary bool, fn func()) {
	fluent.DialogButton(fluent.DialogButtonOptions{
		Label: label, Primary: primary, PadX: 12, PadY: 6, FontSize: 12,
		Colors: fluent.DialogButtonColors{
			Fill: pal.chip, Border: pal.buttonBorder, Hover: pal.inputBg, Text: pal.text,
			PrimaryFill: pal.accent, PrimaryBorder: pal.accent,
			PrimaryHover: blend(s.RGBA(0, 0, 0, 1), pal.accent, 0.9),
			PrimaryText:  s.RGBA(255, 255, 255, 1),
		},
		OnClick: fn,
	})
}
