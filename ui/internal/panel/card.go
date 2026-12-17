package panel

import (
	"fmt"
	"strings"
	"time"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// card renders one .list-item.history-item: header, content preview and the
// footer with tag chips on the left and the hover action buttons on the right.
func (p *Panel) card(pal palette, it proto.Item, r ui.ListRow) {
	hover := ui.NewSignal(false)
	selected := func() bool {
		return p.kbSig.Get() && p.chosenSig.Get() == r.Index()
	}
	sensitive := isSensitive(it)

	// 紧凑模式：.history-item.compact { padding: 6px 10px 4px 10px }，正文一行。
	padV, padH, gap := float32(10), float32(8), float32(8)
	if p.compact {
		padV, padH, gap = 6, 10, 4
	}
	// 原版把置顶条目放在列表头部的独立分区里：最后一条置顶记录与第一条
	// 普通记录之间隔 20px，普通记录之间只有 4px（.history-item 在 fluent
	// 主题下的 margin-bottom）。
	idx := ui.Untrack(func() int { return r.Index() })
	marginBottom := float32(4)
	if it.Pinned && idx+1 < len(p.shown) && !p.shown[idx+1].Pinned {
		marginBottom = 20
	}
	card := ui.Column().Style(
		s.Padding(padV, padH), s.Gap(gap), s.Radius(6), s.Margin(0, 0, marginBottom, 0),
		s.Background(pal.card),
		s.BorderWidth(1), s.BorderColor(pal.cardBorder),
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Colors: true, Shadow: true}),
		s.Dynamic(func() s.Attr {
			if selected() {
				// .theme-fluent .history-item.selected
				shadow := s.BoxShadow{X: 0, Y: 8, Blur: 16, Color: s.RGBA(0, 0, 0, 0.08)}
				if p.dark {
					shadow = s.BoxShadow{X: 0, Y: 18, Blur: 36, Color: s.RGBA(0, 0, 0, 0.3)}
				}
				return s.Of(
					s.Background(blend(pal.accent, pal.card, 0.06)),
					s.BorderColor(pal.selBorder),
					s.Shadow(shadow),
				)
			}
			if hover.Get() {
				if p.dark {
					return s.Of(s.Background(pal.cardHover),
						s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 22, Color: s.RGBA(0, 0, 0, 0.25)}))
				}
				return s.Of(s.Background(pal.cardHover),
					s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 8, Color: s.RGBA(0, 0, 0, 0.06)}))
			}
			// .theme-fluent .history-item：box-shadow: var(--shadow-xs)
			if p.dark {
				return s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 10, Color: s.RGBA(0, 0, 0, 0.2)})
			}
			return s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 4, Color: s.RGBA(0, 0, 0, 0.04)})
		}),
	)
	card.OnHover(func(in bool) { hover.Set(in) })

	card.Children(func() {
		p.cardHeader(pal, it)
		ui.Show(func() bool {
			return sensitive && !p.revealSig.Get()[it.ID]
		}, func() {
			p.cardHidden(pal, it)
		}, func() {
			p.cardContent(pal, it)
		})
		p.cardFooter(pal, it, hover, selected)
	})

	// 原版单击卡片即复制并粘贴（onCopy(false)）。
	card.OnClick(func() { p.pasteItem(it, "plain") })

	// 置顶条目可拖拽排序（原版的 pinned reorder）。
	if it.Pinned {
		card.Drag(it.ID)
		card.OnDrop(func(fromID int64, at ui.Point) {
			p.reorderPinned(fromID, it.ID)
		})
	}

	if isRemoteResult(it) {
		card.ContextMenu(func(m *ui.Menu) {
			label := "打开"
			if it.Type == "app" {
				label = "启动应用"
			}
			m.Item(label).Shortcut(0, ui.KeyEnter).OnClick(func() { p.openItem(it) })
		})
	} else {
		card.ContextMenu(func(m *ui.Menu) {
			m.Item("粘贴").Shortcut(0, ui.KeyEnter).OnClick(func() { p.pasteItem(it, "plain") })
			m.Item("粘贴为富文本").Shortcut(ui.Alt, ui.KeyEnter).OnClick(func() { p.pasteItem(it, "rich") })
			m.Item("复制").Shortcut(ui.Cmd, ui.KeyC).OnClick(func() {
				p.hideUnlessPinned()
				_ = p.send(proto.Msg{T: proto.TCopy, ID: it.ID})
			})
			m.Item("用默认应用打开").OnClick(func() { p.openItem(it) })
			m.Item("置顶").Checked(it.Pinned).Shortcut(ui.Cmd, ui.KeyP).OnClick(func() {
				_ = p.send(proto.Msg{T: proto.TPin, ID: it.ID})
			})
			m.Separator()
			m.Item("删除").Shortcut(ui.Cmd, ui.KeyDelete).OnClick(func() {
				p.confirmDeleteItem(it.ID)
			})
		})
	}

	// 紧凑模式的悬停预览（原版 200ms 悬停弹出）。
	if p.compact && !isRemoteResult(it) {
		p.hoverPreview(card, it)
	}
}

func (p *Panel) cardHeader(pal palette, it proto.Item) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		if it.Pinned {
			ui.Icon(gripIcon).Style(s.FontSize(12), s.Opacity(0.5), s.TextColor(pal.muted),
				s.Margin(0, 4, 0, 0))
		}
		// .item-app-info svg { width:14px; opacity:.8 }；有应用图标时用真实图标。
		showAppIcon := it.AppIcon != "" && p.settings["app.show_source_app_icon"] != "false"
		if showAppIcon {
			if bmp := p.bitmap(it.AppIcon); bmp != nil {
				ui.Image(bmp).Style(s.Width(14), s.Height(14), s.Radius(3))
			} else {
				ui.Icon(typeIcon(it.Type)).Style(s.FontSize(14), s.Opacity(0.8), s.TextColor(pal.muted))
			}
		} else {
			ui.Icon(typeIcon(it.Type)).Style(s.FontSize(14), s.Opacity(0.8), s.TextColor(pal.muted))
		}
		// 原版用 /\.exe$/i，大小写都要去掉（WINWORD.EXE 也一样）。
		app := it.App
		if len(app) > 4 && strings.EqualFold(app[len(app)-4:], ".exe") {
			app = app[:len(app)-4]
		}
		if app == "" {
			app = kindLabel(it.Type)
		}
		ui.Text(app).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(pal.muted),
			s.SingleLine(true), s.Grow(1), s.FixedLineHeight(16))
		ui.Text(ago(it.Time)).Style(s.FontSize(10), s.TextColor(pal.faint),
			s.SingleLine(true), s.FixedLineHeight(16))
	})
}

func (p *Panel) cardHidden(pal palette, it proto.Item) {
	// 原版：只露前 3 个字符 + 字符数，图片则盖住并标 SENSITIVE。
	preview := []rune(it.Preview)
	if len(preview) > 3 {
		preview = preview[:3]
	}
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(string(preview)+"...").Style(s.FontSize(13), s.TextColor(pal.muted))
		ui.Text(fmt.Sprintf("(%d 字符)", it.Chars)).Style(s.FontSize(10), s.TextColor(pal.faint))
	})
}

func (p *Panel) cardContent(pal palette, it proto.Item) {
	switch {
	case it.HasThumb:
		// 紧凑模式下缩略图压到 40 高（原版的 compact 图片预览）。
		maxH := 100
		if p.compact {
			maxH = 40
		}
		if bmp := p.thumb(it); bmp != nil {
			bw, bh := bmp.Size()
			h := float32(min(bh, maxH))
			w := h * float32(bw) / float32(max(bh, 1))
			if maxw := p.contentWidth(); w > maxw {
				w = maxw
				h = w * float32(bh) / float32(max(bw, 1))
			}
			// .image-preview { max-height:100px; border-radius:12px; border:1px solid line-soft }
			ui.Image(bmp).Fit(ui.Contain).Style(s.Width(w), s.Height(h), s.Radius(12),
				s.BorderWidth(1), s.BorderColor(pal.cardBorder))
		} else {
			ui.Box().Style(s.Width(p.contentWidth()), s.Height(100), s.Radius(12),
				s.BorderWidth(1), s.BorderColor(pal.cardBorder), s.Background(pal.chip),
				s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Icon(imageIcon).Style(s.FontSize(18), s.TextColor(pal.faint))
			})
		}
	case it.Type == "video":
		// .video-thumbnail-card: 70x48 缩略图 + 播放图标 + 文件名。
		ui.Row().Style(s.Gap(12), s.Padding(6), s.Align(s.Center)).Children(func() {
			box := ui.Box().Style(s.Width(70), s.Height(48), s.Radius(8),
				s.Background(s.RGBA(0, 0, 0, 1)), s.BorderWidth(1), s.BorderColor(pal.cardBorder),
				s.Align(s.Center), s.Justify(s.Center))
			box.Children(func() {
				if bmp := p.thumb(it); bmp != nil {
					ui.Image(bmp).Fit(ui.Cover).Style(s.Width(70), s.Height(48), s.Radius(8))
				} else {
					ui.Icon(playIcon).Style(s.FontSize(16), s.TextColor(s.RGBA(255, 255, 255, 1)))
				}
			})
			ui.Text(fileName(it.Path)).Style(s.FontSize(13), s.FontWeight(700),
				s.TextColor(pal.text), s.SingleLine(true), s.Grow(1))
		})
	case it.Type == "file" || it.Type == "folder":
		paths := splitPaths(it.Path)
		// 多选图片文件：原版并排显示 5 张缩略图（.file-thumbnail-card）。
		if imgs := imagePaths(paths); len(paths) > 1 && len(imgs) == len(paths) {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Gap(4)).Children(func() {
					shown := imgs
					if len(shown) > 5 {
						shown = shown[:5]
					}
					for _, path := range shown {
						path := path
						if bmp := p.fileThumb(path, 34); bmp != nil {
							ui.Image(bmp).Fit(ui.Cover).Style(s.Width(34), s.Height(34), s.Radius(4),
								s.BorderWidth(1), s.BorderColor(pal.cardBorder))
						} else {
							ui.Box().Style(s.Width(34), s.Height(34), s.Radius(4),
								s.Background(pal.chip), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Icon(imageIcon).Style(s.FontSize(14), s.TextColor(pal.faint))
							})
						}
					}
				})
				ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
					ui.Text(fmt.Sprintf("%d 项", len(paths))).Style(s.FontSize(13),
						s.FontWeight(700), s.TextColor(pal.text))
					hint := fileName(imgs[0])
					if len(imgs) > 5 {
						hint += fmt.Sprintf(" +%d", len(imgs)-5)
					}
					ui.Text(hint).Style(s.FontSize(10.5), s.TextColor(pal.muted), s.SingleLine(true))
				})
			})
			return
		}
		// .file-thumbnail-card: 42x42 图标 + 文件名 + 目录（从左侧省略）
		ui.Row().Style(s.Gap(12), s.Padding(5, 6), s.Align(s.Center)).Children(func() {
			box := ui.Box().Style(s.Width(42), s.Height(42), s.Align(s.Center), s.Justify(s.Center))
			box.Children(func() {
				// 原版用 Explorer 的文件图标；单文件时 shell 缩略图能给出同样的图。
				if len(paths) == 1 && isImagePath(paths[0]) {
					if bmp := p.fileThumb(paths[0], 42); bmp != nil {
						ui.Image(bmp).Fit(ui.Contain).Style(s.Width(42), s.Height(42))
						return
					}
				}
				ui.Icon(fileIcon).Style(s.FontSize(24), s.TextColor(pal.text))
			})
			ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
				if len(paths) > 1 {
					ui.Text(fmt.Sprintf("%d 项", len(paths))).Style(s.FontSize(13),
						s.FontWeight(700), s.TextColor(pal.text), s.SingleLine(true))
					ui.Text(fileName(paths[0])+" …").Style(s.FontSize(10.5),
						s.TextColor(pal.muted), s.SingleLine(true))
				} else {
					ui.Text(fileName(it.Path)).Style(s.FontSize(13), s.FontWeight(700),
						s.TextColor(pal.text), s.SingleLine(true))
					ui.Text(dirName(it.Path)).Style(s.FontSize(10.5), s.TextColor(pal.muted), s.SingleLine(true))
				}
			})
		})
	case it.Type == "rich_text" && it.Html != "":
		// 富文本：按原 HTML 的粗体/斜体/颜色/标题渲染，最多 3 行（原版 64px）。
		if spans := p.richSpans(it); len(spans) > 0 {
			ui.Spans(spans).Style(s.MaxLines(3))
		} else {
			ui.Text(firstLine(it.Preview)).Style(s.FontSize(13), s.TextColor(pal.text),
				s.MaxLines(4), s.FixedLineHeight(19.3))
		}
	case it.Type == "app":
		ui.Row().Style(s.Gap(12), s.Padding(5, 6), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(42), s.Height(42), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				if bmp := p.bitmap(it.AppIcon); bmp != nil {
					ui.Image(bmp).Fit(ui.Contain).Style(s.Width(42), s.Height(42), s.Radius(7))
				} else {
					ui.Icon(gridIcon).Style(s.FontSize(22), s.TextColor(pal.text))
				}
			})
			ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
				ui.Text(it.Preview).Style(s.FontSize(13), s.FontWeight(700),
					s.TextColor(pal.text), s.SingleLine(true))
				ui.Text(it.Path).Style(s.FontSize(10.5), s.TextColor(pal.muted), s.SingleLine(true))
			})
		})
	default:
		// .content-preview: 13px，最多 4 行；紧凑模式一行。
		lines := 4
		if p.compact {
			lines = 1
		}
		ui.Text(firstLine(it.Preview)).Style(s.FontSize(13), s.TextColor(pal.text), s.MaxLines(lines))
	}
}

// cardFooter is .item-footer: tags left, the 20x20 action buttons right. The
// buttons are transparent until the card is hovered or selected, as in the CSS.
func (p *Panel) cardFooter(pal palette, it proto.Item, hover *ui.Signal[bool], selected func() bool) {
	ui.Row().Style(s.Margin(4, 0, 0, 0), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Gap(4)).Children(func() {
			ui.Dynamic(func() {
				if p.editSig.Get() == it.ID {
					for _, tag := range it.Tags {
						tag := tag
						chip := ui.Row().Style(s.Padding(2, 8), s.Gap(4), s.Radius(4),
							s.Background(tagColor(tag, pal.card)), s.Align(s.Center))
						chip.Children(func() {
							ui.Text(tag).Style(s.FontSize(10), s.TextColor(s.RGBA(255, 255, 255, 1)))
							ui.Icon(xIcon).Style(s.FontSize(8), s.Opacity(0.7), s.TextColor(s.RGBA(255, 255, 255, 1)))
						})
						chip.OnClick(func() { p.removeTag(it, tag) })
					}
					tagIn := ui.NewSignal("")
					ui.TextInput(tagIn).Placeholder("...").OnSubmit(func() { p.addTag(it, tagIn.Get()) }).
						Label("标签").
						Style(s.FontSize(10), s.Width(60))
					return
				}
				// app.auto_hide_tags：不编辑标签时整块标签区收起（原版
				// .item-tags-placeholder 只占位）。
				if p.autoHideTags() {
					ui.Box().Style(s.Grow(1))
					return
				}
				for _, tag := range it.Tags {
					ui.Row().Style(s.Padding(2, 8), s.Gap(4), s.Radius(4),
						s.Background(tagColor(tag, pal.card)), s.Align(s.Center)).Children(func() {
						ui.Text(tag).Style(s.FontSize(10), s.TextColor(s.RGBA(255, 255, 255, 1)))
					})
				}
			})
		})

		ui.Box().Style(s.Grow(1))
		actions := ui.Row().Style(s.Gap(4), s.Align(s.Center), animateReveal(), s.Dynamic(func() s.Attr {
			if hover.Get() || selected() || p.editSig.Get() == it.ID {
				return s.Opacity(1)
			}
			return s.Opacity(0)
		}))
		actions.Children(func() {
			if isRemoteResult(it) {
				p.action(pal, openIcon, false, func() { p.openItem(it) })
				return
			}
			if isSensitive(it) {
				ui.Dynamic(func() {
					revealed := p.revealSig.Get()[it.ID]
					icon := eyeIcon
					if revealed {
						icon = eyeOffIcon
					}
					p.action(pal, icon, revealed, func() { p.toggleReveal(it.ID) })
				})
			}
			// 便签：文件和视频没有便签（原版同样排除）。
			if p.stickyEnabled() && it.Type != "file" && it.Type != "video" && it.ID != 0 {
				p.action(pal, stickyIcon, false, func() {
					pt := mygo.Screen.CursorScreenPoint()
					_ = p.send(proto.Msg{T: "sticky_create", ID: it.ID, X: pt.X, Y: pt.Y})
				})
			}
			p.action(pal, openIcon, false, func() { p.openItem(it) })
			pin := pinIcon
			if it.Pinned {
				pin = pinOffIcon
			}
			p.action(pal, pin, it.Pinned, func() {
				_ = p.send(proto.Msg{T: proto.TPin, ID: it.ID})
			})
			p.action(pal, tagIcon, p.editSig.Peek() == it.ID, func() {
				if p.editSig.Peek() == it.ID {
					p.setEditing(0)
				} else {
					p.setEditing(it.ID)
				}
			})
			p.action(pal, xIcon, false, func() {
				p.confirmDeleteItem(it.ID)
			})
		})
	})
}

// action is one 20x20 .btn-icon：原版有底、有 1px 边框、粗阴影，不是透明图标。
func (p *Panel) action(pal palette, icon *ui.SVG, active bool, fn func()) {
	bg, border := pal.chip, pal.buttonBorder
	if active {
		bg, border = pal.accent, pal.accent
	}
	btn := ui.Row().Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border), animateColors())
	if active {
		btn.Style(s.Hover(s.Background(pal.accent)))
	} else {
		btn.Style(s.Hover(s.Background(pal.cardHover)))
	}
	hov := ui.NewSignal(false)
	btn.OnHover(hov.Set)
	btn.Children(func() {
		col := pal.muted
		if active {
			if p.dark {
				col = s.RGBA(0, 0, 0, 1)
			} else {
				col = s.RGBA(255, 255, 255, 1)
			}
		}
		fluent.HoverIcon(icon, iconMotion(icon), hov.Get).Style(s.FontSize(12), s.TextColor(col))
	})
	btn.OnClick(fn)
}

func (p *Panel) addTag(it proto.Item, tag string) {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		p.setEditing(0)
		return
	}
	tags := append([]string{}, it.Tags...)
	for _, t := range tags {
		if t == tag {
			return
		}
	}
	tags = append(tags, tag)
	_ = p.send(proto.Msg{T: proto.TTags, ID: it.ID, Tags: tags})
}

func (p *Panel) removeTag(it proto.Item, tag string) {
	tags := make([]string, 0, len(it.Tags))
	for _, t := range it.Tags {
		if t != tag {
			tags = append(tags, t)
		}
	}
	_ = p.send(proto.Msg{T: proto.TTags, ID: it.ID, Tags: tags})
}

// hoverPreview 实现紧凑模式的悬停预览：鼠标停在卡片上 200ms 后弹出大图/全文，
// 对应原版的 compactPreviewController。
func (p *Panel) hoverPreview(card ui.Element, it proto.Item) {
	open := ui.NewSignal(false)
	var timer *time.Timer
	card.OnHover(func(in bool) {
		if in {
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(200*time.Millisecond, func() {
				mygo.RunOnMain(func() { open.Set(true) })
			})
			return
		}
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		open.Set(false)
	})

	pal := p.palette()
	ui.Popover(card, open, func(panel ui.Element) {
		panel.Style(s.Width(320), s.Padding(12), s.Gap(8), s.Radius(8),
			s.Background(pal.surface), s.BorderWidth(1), s.BorderColor(pal.border))
		panel.Children(func() {
			if it.HasThumb {
				if bmp := p.thumb(it); bmp != nil {
					ui.Image(bmp).Fit(ui.Contain).Style(s.Width(296), s.Height(200), s.Radius(6))
				} else {
					ui.Text("缩略图还没生成").Style(s.FontSize(11), s.TextColor(pal.faint))
				}
			} else {
				ui.ScrollView().Style(s.MaxHeight(300)).Children(func() {
					ui.Text(it.Preview).Style(s.FontSize(12), s.TextColor(pal.text))
				})
			}
			ui.Text(fmt.Sprintf("%s · %s", it.App, ago(it.Time))).Style(s.FontSize(10), s.TextColor(pal.faint))
		})
	})
}

// isSensitive mirrors the frontend: a sensitive/password tag hides the content.
func isSensitive(it proto.Item) bool {
	for _, t := range it.Tags {
		switch strings.ToLower(t) {
		case "sensitive", "password", "密码":
			return true
		}
	}
	return false
}

func fileName(path string) string {
	path = strings.TrimRight(path, "\\/")
	if i := strings.LastIndexAny(path, "\\/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func dirName(path string) string {
	path = strings.TrimRight(path, "\\/")
	if i := strings.LastIndexAny(path, "\\/"); i >= 0 {
		return path[:i]
	}
	return ""
}
