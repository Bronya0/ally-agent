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
	activityTabCount
)

// activityCard is per conversation. The two projections publish presence and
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
	previous := c.present.Peek()
	wasActive := c.active[activityPlan] || c.active[activityAgents]
	if previous[tab] == present && c.active[tab] == active {
		return
	}
	choice := activityTabCount
	tabs := activityTabs(previous)
	if i := c.selected.Peek(); i >= 0 && i < len(tabs) {
		choice = tabs[i]
	}
	next := previous
	next[tab] = present
	c.active[tab] = active
	anyActive := c.active[activityPlan] || c.active[activityAgents]
	if wasActive != anyActive {
		c.open.Set(anyActive)
		if anyActive {
			c.manual = false
			choice = tab
		}
	}
	if choice == activityTabCount || !next[choice] {
		c.manual = false
		choice = activityPlan
		if !next[activityPlan] {
			choice = activityAgents
		}
	}
	if !c.manual && anyActive && !c.active[choice] {
		if c.active[activityPlan] {
			choice = activityPlan
		} else {
			choice = activityAgents
		}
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
	label := func(tab activityTab) string {
		if tab == activityPlan {
			return "Plan"
		}
		return locales.Text("子代理")
	}
	uikit.TabbedCard(uikit.TabbedCardOptions[activityTab]{
		Key: t.ID + "-activity", Open: card.open.signal(), Selected: card.selected.signal(),
		Tabs: card.tabs, Label: label, Chevron: iconImage("chevrondown"), Ink: a.secondaryInk(),
		DisclosureLabel: locales.Text("展开/收起活动"),
		OnSelect:        func() { card.manual = true },
		Header: func(tab activityTab, width func() float32) {
			compact := func() bool { w := width(); return w > 0 && w < 650 }
			ui.Text(label(tab)).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.SingleLine(true), s.NoShrink(true))
			if tab == activityPlan {
				ui.Text(func() string {
					plan := st.plan.get()
					return fmt.Sprintf("%d/%d", plan.done, len(plan.steps))
				}).Style(s.FontSize(fsTiny), s.SingleLine(true))
			} else {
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
			}
		},
	}, func(tab activityTab) {
		if tab == activityPlan {
			a.planPanelBody(t)
		} else {
			a.subagentPanelBody(t, counts)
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
