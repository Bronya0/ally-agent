// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"slices"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type activityTab int

const (
	activityPlan activityTab = iota
	activityAgents
	activityServices
	activityScheduled
	activityTabCount
)

// activityCard is per conversation. The projections publish presence and
// active work independently; only the combined batch edges affect disclosure.
type activityCard struct {
	open     viewValue[bool]
	selected viewValue[int] // index among present tabs, as required by TabsBase
	present  viewValue[[activityTabCount]bool]
	active   [activityTabCount]bool
	manual   bool
}

func activityTabs(present [activityTabCount]bool) []activityTab {
	tabs := make([]activityTab, 0, activityTabCount)
	for tab, exists := range present {
		if exists {
			tabs = append(tabs, activityTab(tab))
		}
	}
	return tabs
}

func (c *activityCard) tabs() []activityTab { return activityTabs(c.present.Get()) }

func (c *activityCard) set(tab activityTab, present, active bool) {
	next, running := c.present.Peek(), c.active
	next[tab], running[tab] = present, active
	c.setState(next, running)
}

// All activity sources share the same disclosure and selection lifecycle.
func (c *activityCard) setState(next, running [activityTabCount]bool) {
	previous := c.present.Peek()
	if previous == next && c.active == running {
		return
	}
	wasActive := slices.Contains(c.active[:], true)
	anyActive := slices.Contains(running[:], true)
	choice := activityTabCount
	tabs := activityTabs(previous)
	if i := c.selected.Peek(); i >= 0 && i < len(tabs) {
		choice = tabs[i]
	}
	c.active = running
	if wasActive != anyActive {
		c.open.Set(anyActive)
		if anyActive {
			c.manual = false
			choice = activityTab(slices.Index(running[:], true))
		}
	}
	if choice == activityTabCount || !next[choice] {
		c.manual = false
		choice = activityTabCount
		if i := slices.Index(next[:], true); i >= 0 {
			choice = activityTab(i)
		}
	}
	if !c.manual && anyActive && (choice == activityTabCount || !running[choice]) {
		choice = activityTab(slices.Index(running[:], true))
	}
	if choice == activityTabCount {
		c.open.Set(false)
	}
	c.selected.Set(slices.Index(activityTabs(next), choice))
	c.present.Set(next)
}

func (a *desktop) activityPanel(t *conversation) {
	st := t.uiState()
	card := st.card
	overview := ui.NewMemo(st.agents.counts)
	counts := func() [agentCountSize]int { return overview.Get().total }
	secondary := a.secondaryInk()
	tasks := ui.NewMemo(func() workspaceTaskActivity { return a.tasksF.data.get().activityFor(t.Workspace) })
	label := func(tab activityTab) string {
		switch tab {
		case activityPlan:
			return "Plan"
		case activityAgents:
			return locales.Text("子代理")
		case activityServices:
			return locales.Text("后台服务")
		default:
			return locales.Text("定时任务")
		}
	}
	uikit.TabbedCard(uikit.TabbedCardOptions[activityTab]{
		Key: t.ID + "-activity", Open: card.open.signal(), Selected: card.selected.signal(),
		Tabs: card.tabs, Label: label, Chevron: iconImage("chevrondown"), Ink: a.secondaryInk(),
		DisclosureLabel: locales.Text("展开/收起活动"),
		OnSelect:        func() { card.manual = true },
		Header: func(tab activityTab, width func() float32) {
			compact := func() bool { w := width(); return w > 0 && w < 650 }
			crowded := func() bool { return len(card.tabs()) > 2 && compact() }
			ui.Text(func() string {
				if crowded() && width() < 420 && tab == activityServices {
					return "Svc"
				}
				if crowded() && width() < 420 && tab == activityScheduled {
					return "Cron"
				}
				return label(tab)
			}).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.SingleLine(true), s.NoShrink(true))
			switch tab {
			case activityServices, activityScheduled:
				ui.Text(func() string {
					data := tasks.Get()
					count := data.services
					if tab == activityScheduled {
						count = data.scheduled
					}
					return fmt.Sprintf("%d/%d", count.running, count.total)
				}).Style(s.FontSize(fsTiny), s.SingleLine(true), s.NoShrink(true))
			case activityPlan:
				ui.Text(func() string {
					plan := st.plan.get()
					return fmt.Sprintf("%d/%d", plan.done, len(plan.steps))
				}).Style(s.FontSize(fsTiny), s.SingleLine(true))
			case activityAgents:
				ui.Show(crowded, func() {
					ui.Text(func() string {
						v := counts()
						return fmt.Sprint(v[agentCountRunning] + v[agentCountWaiting] + v[agentCountQueued])
					}).Style(s.FontSize(fsTiny), s.SingleLine(true))
				})
				ui.Show(func() bool { return !crowded() }, func() {
					ui.Row().Style(s.MinWidth(0), s.Overflow(s.ClipX), s.Gap(9), s.Align(s.Center)).Children(func() {
						ui.DynamicOn(compact, func(narrow bool) {
							compactLive := func() bool {
								v := counts()
								return narrow && v[agentCountQueued] > 0 && v[agentCountRunning]+v[agentCountWaiting] > 0
							}
							ui.Show(compactLive, func() {
								summary := func() string { return agentCountsSummary(counts()) }
								uikit.Tooltip(ui.Text(func() string { return compactAgentLiveCounts(counts()) }).Label(summary).Style(
									s.FontSize(fsTiny), s.FontWeight(s.Regular), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Shrink(1)), summary)
							})
							ui.Show(func() bool { return !compactLive() }, func() {
								agentCountLabel(overview.Get, agentCountWaiting, secondary)
								agentCountLabel(overview.Get, agentCountRunning, secondary)
								agentCountLabel(overview.Get, agentCountQueued, secondary)
							})
							// On a narrow chat reserve room for the plan progress and
							// actionable children. History remains in the agent list.
							ui.Show(func() bool {
								v := counts()
								return !narrow || v[agentCountRunning]+v[agentCountWaiting]+v[agentCountQueued] == 0
							}, func() {
								aggregate := func() bool { return narrow && agentTerminalTypes(counts()) > 1 }
								ui.Show(aggregate, func() {
									summary := func() string { return agentTerminalSummary(counts()) }
									uikit.Tooltip(ui.Text(func() string {
										return fmt.Sprintf("%d Ended", agentTerminalCount(counts()))
									}).Label(summary).Style(s.FontSize(fsTiny), s.FontWeight(s.Regular), s.TextColor(secondary), s.SingleLine(true), s.NoShrink(true),
										s.When(func() bool { return agentTerminalCount(overview.Get().current) > 0 }, s.TextColor(s.Palette.Text))), summary)
								})
								ui.Show(func() bool { return !aggregate() }, func() {
									for _, bucket := range agentTerminalBuckets {
										agentCountLabel(overview.Get, bucket, secondary)
									}
								})
							})
						})
					})
				})
			}
		},
	}, func(tab activityTab) {
		switch tab {
		case activityPlan:
			a.planPanelBody(t)
		case activityAgents:
			a.subagentPanelBody(t, counts)
		case activityServices, activityScheduled:
			a.taskActivityBody(t, tab)
		}
	})
}

// A small header keeps Run, Queue and Wait distinct without making the Plan tab
// or disclosure unreachable. The tooltip preserves the full words and totals.
func compactAgentLiveCounts(v [agentCountSize]int) string {
	parts := make([]string, 0, 3)
	for _, item := range []struct {
		bucket agentCount
		label  string
	}{{agentCountRunning, "R"}, {agentCountQueued, "Q"}, {agentCountWaiting, "W"}} {
		if n := v[item.bucket]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d%s", n, item.label))
		}
	}
	return strings.Join(parts, " · ")
}

func agentTerminalCount(v [agentCountSize]int) int {
	return v[agentCountFailed] + v[agentCountTimeout] + v[agentCountLimit] + v[agentCountFinished] + v[agentCountCancelled]
}

var agentTerminalBuckets = [...]agentCount{agentCountFailed, agentCountTimeout, agentCountLimit, agentCountFinished, agentCountCancelled}

func agentTerminalTypes(v [agentCountSize]int) int {
	n := 0
	for _, bucket := range agentTerminalBuckets {
		if v[bucket] > 0 {
			n++
		}
	}
	return n
}

func agentTerminalSummary(v [agentCountSize]int) string {
	parts := make([]string, 0, 5)
	for _, bucket := range agentTerminalBuckets {
		if n := v[bucket]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, agentCountLabels[bucket].label))
		}
	}
	return strings.Join(parts, " · ")
}

func agentCountsSummary(v [agentCountSize]int) string {
	live := fmt.Sprintf("%d Run · %d Queue · %d Wait", v[agentCountRunning], v[agentCountQueued], v[agentCountWaiting])
	if terminal := agentTerminalSummary(v); terminal != "" {
		return live + " · " + terminal
	}
	return live
}
