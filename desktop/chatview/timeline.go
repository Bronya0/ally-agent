// SPDX-License-Identifier: GPL-3.0-only

// Package chatview connects a conversation's ordered row identities to the
// native virtual list. The caller owns history; the view only owns what is
// mounted and its scroll position.
package chatview

import (
	"slices"

	"github.com/egoist/mygo/ui"
)

// Body is the current source of a streaming assistant row. A completed
// stream runs through the same Markdown mount as its deltas.
type Body struct {
	Markdown string
	Done     bool
}

// Timeline lives with one conversation. All its methods are UI-thread only.
// Ordinary deltas update a mounted Body, not the collection of row identities.
type Timeline[T comparable, K comparable] struct {
	rows      *ui.Signal[[]T]
	key       func(T) K
	scroll    *ui.ScrollState
	view      *ui.ListElement[T, K]
	following bool
	streams   map[K]*ui.Signal[Body]
	fragments map[K]*ui.Signal[uint64]
}

func NewTimeline[T comparable, K comparable](rows []T, key func(T) K) *Timeline[T, K] {
	return &Timeline[T, K]{
		rows:      ui.NewSignalFunc(rows, slices.Equal[[]T, T]),
		key:       key,
		following: true,
	}
}

// SetRows publishes an immutable slice of lightweight row descriptors. Only
// call it for changes in which rows draw, not for the content of a row.
func (t *Timeline[T, K]) SetRows(rows []T) { t.rows.Set(rows) }

// Rows tracks structural changes only. The published descriptors are read-only.
func (t *Timeline[T, K]) Rows() []T { return t.rows.Get() }

// FirstVisible tracks scrolling as well as changes to row identities. Visible
// itself only reports the last layout and is not a reactive read.
func (t *Timeline[T, K]) FirstVisible() (row T, ok bool) {
	rows := t.Rows()
	if t.view != nil {
		t.scroll.Y()
		first, last := t.view.Visible()
		if first >= 0 && first < last && first < len(rows) {
			return rows[first], true
		}
	}
	return row, false
}

// Empty tracks whether the list currently has any rows.
func (t *Timeline[T, K]) Empty() bool { return len(t.rows.Get()) == 0 }

// Mount delegates virtualization, user scroll intent, variable row heights,
// scroll anchoring and follow animation to MyGo. TrackScroll saves the top
// row and its intra-row offset when a conversation goes out of view.
func (t *Timeline[T, K]) Mount(build func(T, ui.ListRow)) *ui.ListElement[T, K] {
	list := ui.List(t.rows, t.key, build).FollowEnd().FollowAnimation(ui.Smooth)
	if t.following || t.scroll == nil {
		// The conversation may have grown while hidden. A reader following
		// the end wants the new end, not the last saved pixel position.
		t.scroll = ui.NewScrollState()
	} else {
		list.HoldPlace()
	}
	list.TrackScroll(t.scroll)
	t.view = list
	ui.OnCleanup(func() {
		if t.view == list {
			t.following = ui.Untrack(list.AtEnd)
			t.view = nil
		}
	})
	return list
}

// View is nil when the conversation has no mounted viewport.
func (t *Timeline[T, K]) View() *ui.ListElement[T, K] { return t.view }

func (t *Timeline[T, K]) FollowLatest() {
	t.following = true
	if t.view != nil {
		// Let layout resolve the end after all pending row updates.
		// A row index captured here can become an interior row by layout.
		t.view.FollowEnd()
	}
}

// Stream subscribes the currently mounted row to deltas for key. Do not
// call it from an attribute binding: call it once in the row builder.
func (t *Timeline[T, K]) Stream(key K, initial Body) *ui.Signal[Body] {
	body := ui.NewSignal(initial)
	if t.streams == nil {
		t.streams = make(map[K]*ui.Signal[Body])
	}
	t.streams[key] = body
	ui.OnCleanup(func() {
		if t.streams[key] == body {
			delete(t.streams, key)
			if len(t.streams) == 0 {
				t.streams = nil
			}
		}
	})
	return body
}

// Publish is O(1) and does not save any off-screen data. Such a row will
// read the latest content from the caller's history when it mounts.
func (t *Timeline[T, K]) Publish(key K, body func() Body) {
	if signal := t.streams[key]; signal != nil {
		signal.Set(body())
	}
}

// Fragment mounts a tool row's body separately from its native List row.
// One mounted fragment may be registered for a given key. The list's scroll
// position and unrelated rows do not depend on this revision.
func (t *Timeline[T, K]) Fragment(key K, build func()) {
	rev := ui.NewSignal(uint64(0))
	if t.fragments == nil {
		t.fragments = make(map[K]*ui.Signal[uint64])
	}
	t.fragments[key] = rev
	ui.OnCleanup(func() {
		if t.fragments[key] == rev {
			delete(t.fragments, key)
			if len(t.fragments) == 0 {
				t.fragments = nil
			}
		}
	})
	ui.DynamicOn(rev.Get, func(uint64) { build() })
}

// Refresh invalidates only the mounted fragment. Offscreen changes stay in
// the conversation's model and are read if the row is mounted again.
func (t *Timeline[T, K]) Refresh(key K) {
	if rev := t.fragments[key]; rev != nil {
		rev.Set(rev.Peek() + 1)
	}
}
