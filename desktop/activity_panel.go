// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"slices"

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
	counts := ui.NewMemo(st.agents.counts)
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
			compact := func() bool { w := width(); return w > 0 && w < 340 }
			if tab == activityAgents {
				ui.Show(func() bool { return !compact() }, func() {
					ui.Icon(iconImage("chat")).Style(s.Width(14), s.Height(14), s.NoShrink(true))
				})
			}
			ui.Text(label(tab)).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.SingleLine(true), s.NoShrink(true))
			if tab == activityPlan {
				ui.Text(func() string {
					plan := st.plan.get()
					return fmt.Sprintf("%d/%d", plan.done, len(plan.steps))
				}).Style(s.FontSize(fsTiny), s.SingleLine(true))
			} else {
				ui.Row().Style(s.MinWidth(0), s.Overflow(s.ClipX), s.Gap(9), s.Align(s.Center)).Children(func() {
					ui.DynamicOn(compact, func(narrow bool) {
						agentCountLabel(counts.Get, agentCountWaiting, pillWarn, "Waiting", narrow, "Wait")
						agentCountLabel(counts.Get, agentCountActive, pillAccent, "Running", narrow, "Run")
						// On a narrow chat reserve room for the plan progress and
						// actionable children. History remains in the agent list.
						ui.Show(func() bool {
							v := counts.Get()
							return !narrow || v[agentCountActive]+v[agentCountWaiting] == 0
						}, func() {
							if narrow {
								summary := func() string {
									v := counts.Get()
									return fmt.Sprintf("%d Fail · %d Finish · %d Cancel", v[agentCountFailed], v[agentCountFinished], v[agentCountCancelled])
								}
								uikit.Tooltip(ui.Text(func() string {
									v := counts.Get()
									return fmt.Sprintf("%d Ended", v[agentCountFailed]+v[agentCountFinished]+v[agentCountCancelled])
								}).Label(summary).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.SingleLine(true), s.NoShrink(true)), summary)
								return
							}
							agentCountLabel(counts.Get, agentCountFailed, pillDanger, "Fail", false, "")
							agentCountLabel(counts.Get, agentCountFinished, pillOK, "Finish", false, "")
							agentCountLabel(counts.Get, agentCountCancelled, pillNeutral, "Cancel", false, "")
						})
					})
				})
			}
		},
	}, func(tab activityTab) {
		if tab == activityPlan {
			a.planPanelBody(t)
		} else {
			a.subagentPanelBody(t, counts.Get)
		}
	})
}
