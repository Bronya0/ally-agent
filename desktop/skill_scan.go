// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type skillScanEditor struct {
	open         surfaceState
	busy, loaded viewValue[bool]
	base         backend.SkillScanConfig
	draft        viewData[backend.SkillScanConfig]
}

func (a *desktop) openSkillScanDialog() {
	s := &a.skillsF.Scan
	if s.busy.Peek() || a.core == nil || a.win == nil {
		return
	}
	s.loaded.Set(false)
	s.busy.Set(true)
	s.open.Set(true)
	go func() {
		cfg, err := a.core.GetSkillScanConfig()
		a.win.Update(func() {
			s.busy.Set(false)
			if a.closing || !s.open.Peek() {
				return
			}
			if err != nil {
				s.open.Set(false)
				a.notifyError(err.Error())
				return
			}
			s.base = cfg
			s.draft.set(cfg)
			s.loaded.Set(true)
		})
	}()
}

func (s *skillScanEditor) toggle(rule string, on bool) {
	next := s.draft.peek()
	next.DisabledRules = slices.Clone(next.DisabledRules)
	if on {
		next.DisabledRules = slices.DeleteFunc(next.DisabledRules, func(id string) bool { return id == rule })
	} else if !slices.Contains(next.DisabledRules, rule) {
		next.DisabledRules = append(next.DisabledRules, rule)
	}
	s.draft.set(next)
}

func (a *desktop) chooseSkillScanDir() {
	s := &a.skillsF.Scan
	if s.busy.Peek() || !s.loaded.Peek() || a.core == nil || a.win == nil {
		return
	}
	s.busy.Set(true)
	go func() {
		path, err := a.core.SelectDirectory("")
		a.win.Update(func() {
			s.busy.Set(false)
			if a.closing || !s.open.Peek() {
				return
			}
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if path == "" {
				return
			}
			next := s.draft.peek()
			if !slices.Contains(next.ExtraDirs, path) {
				next.ExtraDirs = append(slices.Clone(next.ExtraDirs), path)
				s.draft.set(next)
			}
		})
	}()
}

func (a *desktop) saveSkillScanDialog() {
	s := &a.skillsF.Scan
	if s.busy.Peek() || !s.loaded.Peek() || a.core == nil || a.win == nil {
		return
	}
	next, base := s.draft.peek(), s.base
	s.busy.Set(true)
	go func() {
		err := a.core.SaveSkillScanConfig(next, base)
		a.win.Update(func() {
			s.busy.Set(false)
			if a.closing {
				return
			}
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			s.open.Set(false)
			a.notifySuccess(locales.Text("设置已保存"))
		})
	}()
}

func (a *desktop) skillScanDialog() {
	s := &a.skillsF.Scan
	a.formDialog(&s.open, widthModalWide, 540, locales.Text("技能扫描目录"), locales.Text("全局配置，扫描结果在新会话中生效。"), func() {
		ui.Show(func() bool { return !s.loaded.Get() }, func() { busyRow(locales.Text("正在读取技能…"), a.secondaryInk()) })
		ui.Show(s.loaded.Get, func() {
			uikit.SectionHeader(locales.Text("内置扫描规则"), nil)
			fieldNote(locales.Text("每条规则同时适用于当前工作区和用户主目录。关闭规则不删除任何文件。"), a.secondaryInk())
			for _, rule := range []struct{ id, path string }{{"agents", ".agents/skills"}, {"claude", ".claude/skills"}, {"codex", ".codex/skills"}} {
				on := s.draft.peek().Enabled(rule.id)
				// Each mounted switch has its own binding; the draft is changed
				// only by its callback, keeping the other rows and focus stable.
				ui.Row().Key("skill-rule-"+rule.id).Style(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Gap(gapField)).Children(func() {
					ui.Text(rule.path).Style(style.FontSize(fsBody), style.Grow(1), style.MinWidth(0), style.SingleLine(true)).TooltipTruncated()
					uikit.Switch(&on, rule.path).Key("scan-rule-" + rule.id).Disabled(s.busy.Get).OnChange(func() { s.toggle(rule.id, on) })
				})
			}
			uikit.SectionHeader(locales.Text("额外扫描目录"), func() {
				pageAction(locales.Text("添加目录"), "folderopen").Disabled(s.busy.Get).OnClick(a.chooseSkillScanDir)
			})
			fieldNote(locales.Text("扫描每个目录下的 <技能名>/SKILL.md；移除目录只取消扫描，不删除文件。"), a.secondaryInk())
			s.draft.show(func(cfg backend.SkillScanConfig) {
				if len(cfg.ExtraDirs) == 0 {
					fieldNote(locales.Text("暂无额外扫描目录"), a.secondaryInk())
					return
				}
				for _, path := range cfg.ExtraDirs {
					rowCard("skill-dir-"+path, func() {
						ui.Row().Style(style.Align(style.Center), style.Gap(gapField)).Children(func() {
							uikit.EllipsisText(path, uikit.EllipsisOptions{Size: fsSmall, Selectable: true}).Style(style.Grow(1), style.MinWidth(0))
							cardFlat(locales.Text("移除")).Key("remove-" + path).Label(locales.Text("移除 ") + path).Disabled(s.busy.Get).OnClick(func() {
								next := s.draft.peek()
								next.ExtraDirs = slices.DeleteFunc(slices.Clone(next.ExtraDirs), func(p string) bool { return p == path })
								s.draft.set(next)
							})
						})
					})
				}
			})
			fieldNote(locales.Text("同名优先级：项目 > 用户 > 额外 > 内置。同级按规则和目录顺序扫描。"), a.secondaryInk())
		})
	}, func() {
		flat(locales.Text("取消")).OnClick(func() { s.open.Set(false) })
		primary(locales.Text("保存")).Disabled(func() bool { return s.busy.Get() || !s.loaded.Get() }).OnClick(a.saveSkillScanDialog)
	})
}
