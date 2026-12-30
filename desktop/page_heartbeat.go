// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type heartbeatChoice struct {
	key, label, endpoint, provider string
	rank                           int
}

type heartbeatDialogState struct {
	open     surfaceState
	saving   viewValue[bool]
	probing  viewValue[bool]
	interval string
	choices  []heartbeatChoice
	health   viewData[map[string]backend.HeartbeatHealth]
}

func (a *desktop) openHeartbeat() {
	h := &a.heartbeat
	if h.saving.Peek() {
		return
	}
	minutes, health := a.core.HeartbeatSnapshot()
	h.probing.Set(a.core.HeartbeatRunning())
	h.interval = strconv.Itoa(minutes)
	h.health.set(health)
	h.choices = make([]heartbeatChoice, 0, len(health))
	if len(health) > 0 {
		for _, m := range a.config.Models {
			key := m.HeartbeatKey()
			if _, ok := health[key]; ok {
				h.choices = append(h.choices, heartbeatModel(m, key))
			}
		}
		h.sortChoices()
	}
	h.open.Set(true)
}

func heartbeatModel(m backend.ModelConfig, key string) heartbeatChoice {
	provider := m.ProviderName
	if provider == "" {
		provider = customProviderName
	}
	label := modelTitle(m)
	if m.DisplayName != "" && m.DisplayName != m.Model {
		label += " (" + m.Model + ")"
	}
	return heartbeatChoice{key: key, label: label, endpoint: m.BaseURL, provider: provider}
}

// A live refresh should never move a remove button under the pointer.
func (h *heartbeatDialogState) sortChoices() {
	for i := range h.choices {
		c := &h.choices[i]
		v := h.health.peek()[c.key]
		switch {
		case v.Total == 0:
			c.rank = 2
		case v.OK:
			c.rank = 0
		default:
			c.rank = 1
		}
	}
	sort.SliceStable(h.choices, func(i, j int) bool {
		l, r := h.choices[i], h.choices[j]
		if l.rank != r.rank {
			return l.rank < r.rank
		}
		if l.provider != r.provider {
			return l.provider < r.provider
		}
		return l.label < r.label
	})
}

func (a *desktop) closeHeartbeat() {
	h := &a.heartbeat
	h.open.Set(false)
	h.choices = nil
	h.health.set(nil)
}

func (a *desktop) refreshHeartbeat() {
	if a.heartbeat.open.Peek() {
		_, health := a.core.HeartbeatSnapshot()
		a.heartbeat.health.set(health)
		a.heartbeat.probing.Set(a.core.HeartbeatRunning())
	}
}

func (a *desktop) triggerHeartbeat() {
	if err := a.core.TriggerHeartbeat(); err != nil {
		a.notifyError(err.Error())
		return
	}
	a.refreshHeartbeat()
}

func (a *desktop) saveHeartbeat() {
	h := &a.heartbeat
	minutes, _ := strconv.Atoi(h.interval)
	keys := make([]string, 0, len(h.choices))
	for _, c := range h.choices {
		keys = append(keys, c.key)
	}
	h.saving.Set(true)
	go func() {
		err := a.core.SaveHeartbeat(minutes, keys)
		a.win.Update(func() {
			h.saving.Set(false)
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			a.closeHeartbeat()
		})
	}()
}

func (a *desktop) heartbeatDialog() {
	h := &a.heartbeat
	uikit.Dialog(h.open.signal(a.closeHeartbeat), 780, func(panel ui.Element) {
		picker := ui.NewSignal(false)
		size := ui.NewSignal(len(h.choices))
		changed := func() { size.Set(len(h.choices)) }
		toolbar := func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
				ui.Text(locales.Text("探测间隔"))
				ui.Box().Style(s.Width(110)).Children(func() {
					var options []uikit.Option
					for _, v := range backend.HeartbeatIntervals() {
						n := strconv.Itoa(v)
						label := n + " min"
						if v%60 == 0 {
							label = strconv.Itoa(v/60) + " h"
						}
						options = append(options, uikit.Option{Label: label, Value: n})
					}
					uikit.SelectField(&h.interval, options).Key("heartbeat-interval")
				})
				ui.Spacer()
				uikit.Action(locales.Text("全部探测"), uikit.ActionOptions{
					LoadingWhen:  h.probing.Get,
					DisabledWhen: func() bool { return h.saving.Get() || len(h.health.get()) == 0 },
				}).Tooltip(locales.Text("立即探测已保存的模型，新增或移除模型请先保存")).OnClick(a.triggerHeartbeat)
				flat(locales.Text("添加模型")).Disabled(func() bool { return h.saving.Get() || size.Get() >= len(a.config.Models) }).OnClick(func() {
					picker.Set(true)
				})
			})
			ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
				fieldNote(locales.Text("近 72 小时 · 每格 1 小时 · 右侧最新"))
				fieldNote(locales.Text("可用"), s.Palette.Success)
				fieldNote(locales.Text("部分失败"), s.Palette.Warning)
				fieldNote(locales.Text("失败"), s.Palette.Danger)
				fieldNote(locales.Text("无数据"))
			})

		}
		uikit.FormDialogPanel(panel, uikit.FormDialogOptions{Title: locales.Text("心跳探测"), PreferredHeight: 680, CloseLabel: locales.Text("关闭"), CloseIcon: iconImage("close"), OnClose: a.closeHeartbeat, Toolbar: toolbar}, func() {
			ui.DynamicOn(size.Get, func(int) {
				if len(h.choices) == 0 {
					if len(a.config.Models) == 0 {
						fieldNote(locales.Text("尚未配置对话模型"))
					} else {
						fieldNote(locales.Text("尚未添加探测模型"))
					}
				}
				for i, c := range h.choices {
					a.heartbeatRow(c, func() { h.choices = slices.Delete(h.choices, i, i+1); changed() })
				}
			})
		}, func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Basis(280)).Children(func() {
				fieldNote(locales.Text("仅运行时探测，可能产生费用。移除并保存后会清除该模型的探测记录。"))
			})
			flat(locales.Text("取消")).OnClick(a.closeHeartbeat)
			primary(locales.Text("保存修改")).Disabled(h.saving.Get).OnClick(a.saveHeartbeat)
		})
		uikit.Dialog(picker, 660, func(p ui.Element) {
			a.heartbeatPicker(p, func() { picker.Set(false) }, changed)
		})
	})
}

// Candidate labels, search strings and checkbox drafts belong to this picker only.
func (a *desktop) heartbeatPicker(panel ui.Element, closePicker, changed func()) {
	h := &a.heartbeat
	added := make(map[string]bool, len(h.choices))
	for _, c := range h.choices {
		added[c.key] = true
	}
	type candidate struct {
		heartbeatChoice
		search  string
		checked bool
	}
	models := a.config.Models
	recent := a.recentChatModels()
	candidates := make([]candidate, len(models))
	for i, m := range models {
		key := m.HeartbeatKey()
		if added[key] {
			continue
		}
		candidates[i] = candidate{heartbeatChoice: heartbeatModel(m, key), search: chatModelSearchText(m)}
	}
	query := ui.NewSignal("")
	provider := ui.NewSignal(a.modelProvider.Peek())
	list := ui.NewMemoFunc(func() chatModelList {
		terms := strings.Fields(strings.ToLower(query.Get()))
		return matchingChatModels(models, recent, func(i int) bool {
			c := &candidates[i]
			if c.key == "" {
				return false
			}
			for _, term := range terms {
				if !strings.Contains(c.search, term) {
					return false
				}
			}
			return true
		})
	}, nil)
	count := ui.NewSignal(0)
	scroll := ui.NewScrollState()
	reset := func() { scroll.ScrollTo(0, 0) }
	toolbar := func() {
		uikit.SearchFieldSignal(query).Key("heartbeat-search").Label(locales.Text("搜索模型或供应商")).Placeholder(locales.Text("搜索模型或供应商")).Style(s.Width(s.Fill)).OnChange(reset)
		modelProviderTabs("heartbeat-groups", ui.NewScrollState(), list.Get, provider, reset)
	}
	uikit.FormDialogPanel(panel, uikit.FormDialogOptions{Title: locales.Text("选择模型"), PreferredHeight: 580, CloseLabel: locales.Text("关闭"), CloseIcon: iconImage("close"), OnClose: closePicker, Toolbar: toolbar, Scroll: scroll}, func() {
		ui.Dynamic(func() {
			filtered := list.Get()
			selected := filtered.provider(provider.Get())
			if len(filtered.indices) == 0 {
				fieldNote(locales.Text("没有匹配的模型"))
				return
			}
			for _, i := range filtered.indices {
				c := &candidates[i]
				if c.provider != selected {
					continue
				}
				ui.Column().Key(c.key).Style(s.Width(s.Fill)).Children(func() {
					value, commit := uikit.Bind(&c.checked)
					ui.Checkbox(value, c.label).Style(s.FontSize(uikit.FontBody)).OnChange(func() {
						commit()
						if c.checked {
							count.Set(count.Peek() + 1)
						} else {
							count.Set(count.Peek() - 1)
						}
					})
					if c.endpoint != "" {
						uikit.EllipsisText(c.endpoint, uikit.EllipsisOptions{Size: fsTiny})
					}
				})
			}
		})
	}, func() {
		ui.DynamicOn(count.Get, func(n int) { fieldNote(locales.Text("已选择 ") + strconv.Itoa(n)) })
		ui.Spacer()
		flat(locales.Text("取消")).OnClick(closePicker)
		primary(locales.Text("添加")).Disabled(func() bool { return count.Get() == 0 }).OnClick(func() {
			for _, c := range candidates {
				if c.checked {
					h.choices = append(h.choices, c.heartbeatChoice)
				}
			}
			h.sortChoices()
			changed()
			closePicker()
		})
	})
}

func (a *desktop) heartbeatRow(c heartbeatChoice, remove func()) {
	h := &a.heartbeat
	label := c.provider + " · " + c.label
	uikit.ListRow("heartbeat-"+c.key, func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Width(s.Fill), s.Wrap(true)).Children(func() {
			ui.Column().Style(s.Basis(210), s.Grow(1), s.MinWidth(0)).Children(func() {
				uikit.EllipsisText(label, uikit.EllipsisOptions{Size: uikit.FontBody})
				if c.endpoint != "" {
					uikit.EllipsisText(c.endpoint, uikit.EllipsisOptions{Size: fsTiny})
				}
			})
			ui.Column().Style(s.Basis(320), s.Grow(2), s.MinWidth(0), s.Gap(5)).Children(func() {
				current := func() backend.HeartbeatHealth { return h.health.get()[c.key] }
				heartbeatChart(current)
				ui.Text(func() string {
					health := current()
					if health.Total == 0 {
						return locales.Text("等待首次探测")
					}
					status := locales.Text("失败")
					if health.OK {
						status = locales.Text("可用")
					}
					return fmt.Sprintf("%.1f%%  ·  %d/%d     %s  %s  %d ms", 100*float64(health.Good)/float64(health.Total), health.Good, health.Total, time.Unix(health.Last, 0).Format("01-02 15:04"), status, health.Millis)
				}).Style(s.FontSize(fsSmall), s.LineHeight(1.45), s.SingleLine(true), s.TextColor(func() s.Color {
					health := current()
					if health.Total == 0 {
						return a.secondaryInk()
					}
					if health.OK {
						return s.Palette.Success
					}
					return s.Palette.Danger
				})).TooltipTruncated()
			})
			uikit.IconButton("remove-"+c.key, locales.Text("移除 ")+label, iconImage("close"), 28, uikit.IconDanger, remove).Disabled(h.saving.Get)
		})
	})
}

// One draw node per series, independent of the number of observations.
func heartbeatChart(current func() backend.HeartbeatHealth) {
	box := ui.Box().Style(s.Width(s.Fill), s.Height(18)).Label(locales.Text("近 72 小时 · 每格 1 小时 · 右侧最新"))
	ui.Watch(current, func(next, prev backend.HeartbeatHealth) {
		if next.Hours != prev.Hours {
			box.Repaint()
		}
	})
	hover := ui.NewSignal(-1)
	box.OnPointerMove(func(x, _ float32) {
		if w := box.Bounds().W; w > 0 {
			count := len(current().Hours)
			hover.Set(min(count-1, max(0, int(x*float32(count)/w))))
		}
	}).OnHover(func(in bool) {
		if !in {
			hover.Set(-1)
		}
	})
	uikit.Tooltip(box, func() string {
		i := hover.Get()
		h := current()
		if i < 0 || h.AsOf == 0 {
			return locales.Text("近 72 小时 · 每格 1 小时 · 右侧最新")
		}
		end := time.Unix(h.AsOf, 0).Add(-time.Duration(len(h.Hours)-1-i) * time.Hour)
		start := end.Add(-time.Hour)
		status := locales.Text("无数据")
		switch h.Hours[i] {
		case backend.HeartbeatAvailable:
			status = locales.Text("可用")
		case backend.HeartbeatMixed:
			status = locales.Text("部分失败")
		case backend.HeartbeatFailed:
			status = locales.Text("失败")
		}
		return start.Format("01-02 15:04") + " – " + end.Format("01-02 15:04") + " · " + status
	}).TooltipFollowsPointer()
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		h := current()
		step := r.W / float32(len(h.Hours))
		gap := min(float32(1), step/4)
		width, dayEnd := step-gap, step-2*gap
		// Leave a pixel between hours even in the shortest rounded cell.
		scale := p.Scale()
		if pixels := int(step * scale); pixels >= 2 {
			width = min(uikit.StrokeSize(p, width), float32(pixels-1)/scale)
			dayEnd = max(1/scale, width-uikit.StrokeSize(p, gap))
		}
		for i, b := range h.Hours {
			color := s.Palette.Border
			switch b {
			case backend.HeartbeatFailed:
				color = s.Palette.Danger
			case backend.HeartbeatMixed:
				color = s.Palette.Warning
			case backend.HeartbeatAvailable:
				color = s.Palette.Success
			}
			w := width
			if i%24 == 23 {
				w = dayEnd
			}
			p.Fill(ui.Rect{X: r.X + float32(i)*step, Y: r.Y, W: w, H: r.H}, color, 1)
		}
	})
}
