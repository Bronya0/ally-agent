// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"sort"
	"strings"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const skillSourcesHelpText = `技能扫描目录

项目级（当前工作区）
<工作区>/.agents/skills/
<工作区>/.claude/skills/
<工作区>/.codex/skills/

用户级（~ 表示用户主目录）
~/.agents/skills/
~/.claude/skills/
~/.codex/skills/

内置技能随 Ally 发布，不来自上述目录。

同名优先级：项目 > 用户 > 内置。
同级优先级：.agents > .claude > .codex。
目录结构：<技能名>/SKILL.md。
新建只写 .agents/skills；另外两个目录只读兼容。`

func (a *desktop) skillSourcesHelp() {
	badge := ui.Box().Key("skills-source-help").Style(style.Width(22), style.Height(22), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Focusable().Label(locales.Text("技能来源帮助"))
	badge.Children(func() {

		iconGlyph("info", 15).Style(style.TextColor(a.secondaryInk()))
	})
	uikit.Tooltip(badge, locales.Text(skillSourcesHelpText))
}

var skillSources = []struct{ id, label string }{
	{"builtin", "内置"},
	{"project", "项目"},
	{"user", "用户"},
}

func (a *desktop) skillsPageBody() {
	var list *indexedMemo[skillListKey, skillList]
	if a.skillsF.ToggleBusy == nil {
		a.skillsF.ToggleBusy = map[string]bool{}
	}
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {

		a.viewRegion("skill-search", func() {
			uikit.Input(&a.skillsF.Search).Placeholder(locales.Text("搜索")).Key("skill-search").Label(locales.Text("搜索技能")).Style(style.Width(200)).OnChange(func() { a.touchUI("skill-results") })
		})
		list = new(indexedMemo[skillListKey, skillList])
		ui.Spacer()
		flat(locales.Text("刷新")).OnClick(func() { a.loadSkills(true) })
		a.linkMenu("skills-market", [][2]string{{locales.Text("魔搭 ModelScope"), "https://modelscope.cn"}, {"OpenAgentSkill", "https://openagentskill.com"}, {"skills.sh Trending", "https://skills.sh"}})
		primary(locales.Text("添加")).OnClick(func() { a.openSkillDialog() })
	})
	a.viewRegion("skill-results", func() {
		enabled := 0
		for _, s := range a.skills {
			if !a.skillDisabled(s.Name) {
				enabled++
			}
		}
		fieldNote(fmt.Sprintf(locales.Text("%d 个已启用 · %d 个可用"), enabled, len(a.skills)), a.secondaryInk())
		data := list.get(len(a.skills), a.skillsF.Search,
			func(i int) skillListKey { return skillListKeyFor(a.skills[i]) },
			func() skillList { return buildSkillList(a.skills, a.skillsF.Search) })
		filtered := data.indices
		active := ""
		if len(a.skills) > 0 {
			labels, ids := data.labels, data.sources
			if len(ids) > 0 {
				index := 0
				for i, id := range ids {
					if id == a.skillsF.Source {
						index = i
					}
				}
				if index >= len(ids) {
					index = 0
				}
				a.scrollTabs("skills-source", &index, func() {
					a.skillsF.Source = ids[index]
					a.touchUI("skill-results")
				}, labels...)
				active = ids[index]
				filtered = data.groups[active]
			}
		}
		a.pageScroller(pagePane{section: active, query: a.skillsF.Search}).Children(func() {
			ui.Column().Style(style.Gap(gapInline)).Children(func() {
				if a.skillsF.Loading && len(a.skills) == 0 {
					busyRow(locales.Text("正在读取技能…"), a.secondaryInk())
					return
				}
				if len(a.skills) == 0 {
					emptyState(locales.Text("暂无可用技能"), locales.Text("把 SKILL.md 放进 ~/.agents/skills 或项目的 .agents/skills。"), a.secondaryInk())
					return
				}
				if len(filtered) == 0 {
					if strings.TrimSpace(a.skillsF.Search) != "" {
						emptyState(locales.Text("无匹配结果"), "", a.secondaryInk())
					} else {
						emptyState(locales.Text("该来源暂无技能"), "", a.secondaryInk())
					}
					return
				}

				for _, index := range filtered {
					s := a.skills[index]
					disabled := a.skillDisabled(s.Name)
					enabled := !disabled
					rowCard("skill-"+s.Name, func() {
						ui.Row().Style(style.Gap(gapSection), style.Align(style.Center)).Children(func() {
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
								ui.Row().Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
									ui.Text(s.Name).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
									neutralChip(skillSourceLabel(s.Source))
								})
								desc := s.Description
								if desc == "" {
									desc = s.WhenToUse
								}
								if desc == "" {
									desc = locales.Text("无描述")
								}

								uikit.Tooltip(ui.Text(desc).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.SingleLine(true)), desc)
								path := s.Path
								if path == "" {
									path = s.Dir
								}
								if sourceKey(s.Source) == "builtin" {

									uikit.Tooltip(ui.Text(locales.Text("随 Ally 内置")).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.SingleLine(true)), locales.Text("内置技能随应用发布"))
								} else if path != "" {

									link := uikit.Tooltip(ui.Text(path).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.SingleLine(true)), locales.Text("点击在文件管理器中打开: ")+path)
									link.Style(style.Cursor(style.CursorPointer))
									link.OnClick(func() {
										a.job(func() error { return a.core.OpenPathInFileManager(path) })
									})
								}
							})

							skillCardActions(s.Name, s.Path, &enabled, a.skillsF.ToggleBusy[s.Name], func() { a.viewSkill(s.Name) }, func(value bool) { a.toggleSkill(s.Name, value) })
						})
					})
				}
			})
		})
	})
	a.viewRegion("skill-dialogs", a.skillDialog)
	a.viewRegion("skill-viewer", a.skillViewer)
}

func sourceKey(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "builtin":
		return "builtin"
	case "project":
		return "project"
	case "user":
		return "user"
	}
	return "other"
}

type skillListKey struct{ name, description, when, path, dir, source string }

func skillListKeyFor(s backend.SkillDefinition) skillListKey {
	return skillListKey{s.Name, s.Description, s.WhenToUse, s.Path, s.Dir, s.Source}
}

type skillList struct {
	indices         []int
	groups          map[string][]int
	sources, labels []string
}

func buildSkillList(skills []backend.SkillDefinition, search string) skillList {
	query := strings.ToLower(strings.TrimSpace(search))
	out := skillList{groups: map[string][]int{}}
	for i, s := range skills {
		if query != "" {
			haystack := strings.ToLower(s.Name + " " + s.Description + " " + s.WhenToUse + " " + s.Path + " " + s.Dir)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out.indices = append(out.indices, i)
	}
	sort.SliceStable(out.indices, func(i, j int) bool { return skills[out.indices[i]].Name < skills[out.indices[j]].Name })
	for _, i := range out.indices {
		source := sourceKey(skills[i].Source)
		out.groups[source] = append(out.groups[source], i)
	}
	for _, source := range skillSources {
		if count := len(out.groups[source.id]); count > 0 {
			out.sources = append(out.sources, source.id)
			out.labels = append(out.labels, fmt.Sprintf("%s %d", locales.Text(source.label), count))
		}
	}
	return out
}

func skillSourceLabel(source string) string {
	switch sourceKey(source) {
	case "builtin":
		return locales.Text("内置")
	case "project":
		return locales.Text("项目")
	case "user":
		return locales.Text("用户")
	}
	return locales.Text("其他")
}

func (a *desktop) skillDisabled(name string) bool {
	if a.skillsF.Active != nil {
		return !a.skillsF.Active[name]
	}
	for _, disabled := range a.config.DisabledSkills {
		if strings.EqualFold(disabled, name) {
			return true
		}
	}
	return false
}

func (a *desktop) toggleSkill(name string, enabled bool) {
	if a.skillsF.ToggleBusy[name] {
		return
	}
	a.skillsF.ToggleBusy[name] = true
	a.touchUI("skill-results")
	go func() {
		var err error
		if enabled {
			_, err = a.core.ActivateSkill(name)
		} else {
			err = a.core.DeactivateSkill(name)
		}
		a.updateRegions([]string{"skill-results"}, func() {
			delete(a.skillsF.ToggleBusy, name)
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if a.skillsF.Active != nil {
				a.skillsF.Active[name] = enabled
			}
			a.loadSkills()
			a.notifySuccess(fmt.Sprintf(locales.Text("技能 %s 已%s"), name, map[bool]string{true: locales.Text("启用"), false: locales.Text("停用")}[enabled]))
		})
	}()
}

func (a *desktop) publishSkillState(state backend.SkillState) {
	a.skills = state.Skills
	a.skillsF.Active = make(map[string]bool, len(state.Active))
	for _, name := range state.Active {
		a.skillsF.Active[name] = true
	}
	a.touchUI("skill-results")
	a.touchUI("welcome-summary")
	if t := a.current(); t != nil && t.UI != nil && t.UI.CmdOpen {
		a.publishComposerPickers(t)
	}
}

func (a *desktop) loadSkills(manual ...bool) {
	a.skillsF.LoadRevision++
	revision := a.skillsF.LoadRevision
	a.skillsF.Loading = true
	a.touchUI("skill-results")
	refresh := len(manual) > 0 && manual[0]
	go func() {
		var state backend.SkillState
		var err error
		if refresh {
			state, err = a.core.RefreshSkillState()
		} else {
			state, err = a.core.GetSkillState()
		}
		a.win.Update(func() {
			if revision != a.skillsF.LoadRevision {
				return
			}
			a.skillsF.Loading = false
			if err != nil {
				a.touchUI("skill-results")
				a.notifyError(locales.Text("读取技能状态失败：") + err.Error())
				return
			}
			a.publishSkillState(state)
			if refresh {
				a.notifySuccess(locales.Text("技能列表已刷新"))
			}
		})
	}()
}

func (a *desktop) openSkillDialog() {
	a.setSurface(&a.skillsF.AddOpen, true)
	a.touchUI("skill-dialogs")
	a.skillsF.AddTarget = "user"
	a.skillsF.AddName = ""
	a.skillsF.AddDesc = ""
	a.skillsF.AddWhen = ""
	a.skillsF.AddContent = ""
}

func (a *desktop) skillDialog() {
	if !a.skillsF.AddOpen {
		return
	}
	a.formDialog(&a.skillsF.AddOpen, widthModalWide, 680, locales.Text("添加技能"), "", func() {
		fieldLabel(locales.Text("保存位置"))
		target := 0
		if a.skillsF.AddTarget == "project" {
			target = 1
		}

		segmentedInk("skill-target", &target, a.secondaryInk(), locales.Text("用户级"), locales.Text("项目级")).Style(style.AlignSelf(style.Start)).OnChange(func() {
			a.skillsF.AddTarget = []string{"user", "project"}[target]
			a.touchUI("skill-target-note")
		})
		a.viewRegion("skill-target-note", func() {
			switch a.skillsF.AddTarget {
			case "project":
				root := ""
				if t := a.current(); t != nil {
					root = t.Workspace
				}
				fieldNote(fmt.Sprintf(locales.Text("写入 %s/.agents/skills，只对当前工作区生效。"), root), a.secondaryInk())
				if root == "" {
					fieldNote(locales.Text("当前没有打开工作区，无法写入项目级技能。"), a.secondaryInk())
				}
			default:
				fieldNote(locales.Text("写入 ~/.agents/skills/（每个技能一个子目录，里面是 SKILL.md），本机所有工作区都可用。"), a.secondaryInk())
			}
		})
		fieldRowRequired("skill-name", locales.Text("名称"), &a.skillsF.AddName)
		fieldNote(locales.Text("首字符必须是字母或数字，只允许字母、数字、点、短横线和下划线，不能以点结尾。"), a.secondaryInk())
		fieldLabelRequired(locales.Text("描述"))
		textArea("skill-desc", locales.Text("描述"), locales.Text("技能列表用它说明什么时候该用这个技能"), &a.skillsF.AddDesc, 60)
		fieldRow("skill-when", locales.Text("何时使用（可选）"), &a.skillsF.AddWhen, false)
		fieldLabel(locales.Text("SKILL.md 内容"))
		textArea("skill-content", locales.Text("SKILL.md 内容"), locales.Text("这个技能要让模型怎么做？写正文（Markdown）。"), &a.skillsF.AddContent, 200)
	}, func() {
		flat(locales.Text("取消")).OnClick(func() { a.setSurface(&a.skillsF.AddOpen, false); a.touchUI("skill-dialogs") })
		primary(locales.Text("保存")).Disabled(a.skillsF.AddBusy).OnClick(func() { a.saveSkill() })
	})
}

func (a *desktop) viewSkill(name string) {
	a.skillsF.ViewRequestSeq++
	seq := a.skillsF.ViewRequestSeq
	a.setSurface(&a.skillsF.ViewOpen, true)
	a.touchUI("skill-viewer")
	a.skillsF.ViewLoading = true
	a.skillsF.ViewName = name
	a.skillsF.ViewContent = ""
	a.skillsF.ViewError = ""
	go func() {
		content, err := a.core.GetSkill(name)
		a.updateRegions([]string{"skill-viewer"}, func() {
			if !a.skillsF.ViewOpen || a.skillsF.ViewRequestSeq != seq {
				return
			}
			a.skillsF.ViewLoading = false
			if err != nil {
				a.skillsF.ViewError = err.Error()
				return
			}
			a.skillsF.ViewContent = content
		})
	}()
}

func (a *desktop) skillViewer() {
	if !a.skillsF.ViewOpen {
		return
	}

	a.formDialog(&a.skillsF.ViewOpen, widthModalWide, 760, locales.Text("查看技能"), a.skillsF.ViewName, func() {
		switch {
		case a.skillsF.ViewLoading:
			busyRow(locales.Text("正在读取技能内容…"), a.secondaryInk())
		case a.skillsF.ViewError != "":
			inlineError("skill-view-error", a.skillsF.ViewError)
		case a.skillsF.ViewContent == "":
			emptyState(locales.Text("技能内容为空"), "", a.secondaryInk())
		default:
			if a.skillsF.ViewMD == nil {
				a.skillsF.ViewMD = a.readingMarkdownOptions("skill-viewer-markdown")
			}
			a.configureReadingMarkdown(a.skillsF.ViewMD)

			markdown.View(a.skillsF.ViewContent, a.skillsF.ViewMD).Key("skill-viewer-markdown").Style(style.Width(style.Fill)).Style(style.MinWidth(0))
		}
	}, func() {
		flat(locales.Text("关闭")).OnClick(func() { a.setSurface(&a.skillsF.ViewOpen, false); a.touchUI("skill-viewer") })
	})
}

func (a *desktop) saveSkill() {
	if a.skillsF.AddBusy {
		return
	}
	name := strings.TrimSpace(a.skillsF.AddName)
	desc := strings.TrimSpace(a.skillsF.AddDesc)
	if name == "" {
		a.notify(locales.Text("请填写技能名称"))
		return
	}
	if desc == "" {
		a.notify(locales.Text("请填写描述（技能列表用它说明什么时候该用这个技能）"))
		return
	}
	draft := backend.SkillDraft{
		Target:      a.skillsF.AddTarget,
		Name:        name,
		Description: desc,
		WhenToUse:   strings.TrimSpace(a.skillsF.AddWhen),
		Content:     a.skillsF.AddContent,
	}
	a.skillsF.AddBusy = true
	a.touchUI("skill-dialogs")
	go func() {
		path, err := a.core.SaveSkill(draft)
		a.updateRegions([]string{"skill-dialogs"}, func() {
			a.skillsF.AddBusy = false
			if err != nil {
				a.notifyError(locales.Text("保存技能失败：") + err.Error())
				return
			}
			a.setSurface(&a.skillsF.AddOpen, false)
			a.skillsF.Search = ""
			a.skillsF.Source = draft.Target
			a.touchUI("skill-search")
			a.loadSkills()
			a.notifySuccess(locales.Text("技能已保存：") + path)
		})
	}()
}

// Busy feedback stays inside the fixed-size switch; adjacent actions never move.
func skillCardActions(name, _ string, enabled *bool, busy bool, view func(), toggle func(bool)) ui.Element {
	return ui.Row().Style(style.NoShrink(true), style.Gap(gapSection), style.Align(style.Center)).Children(func() {

		uikit.Tooltip(cardFlat(locales.Text("查看")), locales.Text("查看 SKILL.md 内容")).OnClick(view)

		uikit.SwitchWithOptions(enabled, name, uikit.SwitchOptions{Loading: busy}).Key("enabled").OnChange(func() { toggle(*enabled) })
	})
}
