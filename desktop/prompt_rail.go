// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (t *conversation) promptRail(viewport, plan ui.Element, list *ui.ListElement[chatRow, chatRow], contentCap func() float32) {
	feed := t.chatTimeline()
	pane, area, footer := viewport.Size(), list.Size(), plan.Size()
	ui.Show(func() bool {
		size := area.Get()
		return size.Height >= 120 && (size.Width-contentCap())/2 >= uikit.SectionRailInset
	}, func() {
		// Message positions are stable only within one history. Retire the hover,
		// list keys and scroll position together when a rewrite reuses positions.
		ui.DynamicOn(func() uint64 {
			feed.Rows()
			return t.historyEpoch
		}, func(epoch uint64) {
			items := t.promptRailItems(feed)
			valid := func(i int) bool {
				return epoch == t.historyEpoch && i >= 0 && i < len(t.Messages) && str(t.Messages[i], "role") == "user"
			}
			ui.Show(func() bool { return len(items()) >= 2 }, func() {
				uikit.SectionRail(uikit.SectionRailOptions[int]{
					Key: t.ID + "-prompts", Label: locales.Text("提问"), Items: items,
					Height: func() float32 { return area.Get().Height },
					Center: func() float32 { return pane.Get().Height - footer.Get().Height - area.Get().Height/2 },
					Current: func() int {
						first, ok := feed.FirstVisible()
						if !ok || list.AtEnd() {
							return len(items()) - 1
						}
						i, _ := slices.BinarySearch(items(), first.message+1)
						return max(0, i-1)
					},
					Text: func(i int) string {
						if !valid(i) {
							return ""
						}
						return short(strings.TrimSpace(str(t.Messages[i], "content")), 180)
					},
					Jump: func(i int) {
						if valid(i) {
							list.ScrollTo(t.rowOfMessage(i), style.Start)
						}
					},
				})
			})
		})
	})
}

// Within an epoch, user positions only append. Borrow that immutable prefix
// unless a textless prompt requires a filtered index. Never copy message bodies.
func (t *conversation) promptRailItems(feed *transcriptTimeline) func() []int {
	seen := 0
	var filtered []int
	return ui.NewMemoFunc(func() []int {
		feed.Rows()
		users := t.cachedTranscriptRows().users
		for ; seen < len(users); seen++ {
			i := users[seen]
			if strings.TrimSpace(str(t.Messages[i], "content")) == "" {
				if filtered == nil {
					filtered = make([]int, seen, len(users))
					copy(filtered, users[:seen])
				}
			} else if filtered != nil {
				filtered = append(filtered, i)
			}
		}
		if filtered != nil {
			return filtered[:len(filtered):len(filtered)]
		}
		return users[:len(users):len(users)]
	}, func(a, b []int) bool { return len(a) == len(b) }).Get
}
