package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FilterBarOptions configures a management toolbar. A nil Search makes this a
// regular action toolbar. The caller owns the query signal and action state; a
// stable key keeps the input mounted when the filtered list changes.
type FilterBarOptions struct {
	Key                      any
	Search                   *ui.Signal[string]
	SearchKey                any
	SearchLabel, Placeholder string
	SearchWidth              float32
	// Tabs occupies the flexible leading lane. The search control keeps
	// its parent and focus when category labels change or the bar wraps.
	Tabs func()
}

func FilterBar(o FilterBarOptions, leading, actions func()) ui.Element {
	row := ui.Row().Style(s.Gap(GapField), s.Align(s.Center), s.Wrap(true))
	if o.Key != nil {
		row.Key(o.Key)
	}
	return row.Children(func() {
		if o.Tabs != nil {
			ui.Column().Style(s.Basis(266), s.Grow(1), s.MinWidth(0), s.MaxWidth(s.Percent(100))).Children(o.Tabs)
		}
		filters := func() {
			if o.Search != nil {
				width := o.SearchWidth
				if width <= 0 {
					width = 212
				}
				field := SearchFieldSignal(o.Search).Placeholder(o.Placeholder).Label(o.SearchLabel).Style(s.Width(width), s.MaxWidth(s.Percent(100)), s.FontSize(FontSmall))
				if o.SearchKey != nil {
					field.Key(o.SearchKey)
				}
			}
			if leading != nil {
				leading()
			}
		}
		if o.Tabs != nil && leading != nil {
			ui.Row().Style(s.MaxWidth(s.Percent(100)), s.Wrap(true), s.Align(s.Center), s.Gap(GapField)).Children(filters)
		} else {
			filters()
		}
		if actions != nil {
			if o.Tabs == nil {
				ui.Spacer()
			}
			actions()
		}
	})
}

// FormGrid lays out a set of equal or proportional form columns. Keep the
// fields and their keys with the caller; no validation or draft is owned here.
// With no weights the default is two equal-width columns.
func FormGrid(key any, build func(), weights ...float32) ui.Element {
	if len(weights) == 0 {
		weights = []float32{1, 1}
	}
	tracks := make([]s.Track, len(weights))
	for i, weight := range weights {
		if weight <= 0 {
			weight = 1
		}
		tracks[i] = s.Fr(weight)
	}
	return ui.Box().Key(key).Style(s.Columns(s.Tracks(tracks...)), s.Width(s.Fill), s.Gap(GapSection)).Children(build)
}

// CardGrid lays out equal-width card columns with the kit's management-page gap.
// The number of columns is a page decision, not a style variant.
func CardGrid(key any, columns int, build func()) ui.Element {
	if columns < 1 {
		columns = 1
	}
	return ui.Box().Key(key).Style(s.Columns(s.Repeat(columns, s.Fr(1))), s.Gap(GapField)).Children(build)
}

// WrapGrid presents dashboard cards on equal-height rows, wrapping when their
// caller-configured basis no longer fits. Card sizing uses GridCard below.
func WrapGrid(key any, build func()) ui.Element {
	return ui.Row().Key(key).Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Stretch), s.Gap(GapSection)).Children(build)
}

// GridCard uses the ordinary card surface with flexible dashboard sizing.
func GridCard(key any, basis float32, build func()) ui.Element {
	return Card(key, PadList, RadiusCard, build).Style(s.Gap(GapSection), s.Basis(basis), s.Grow(1), s.MinWidth(0))
}

// ListHeaderOptions keeps the header visual consistent across management rows.
// The optional TitleContent is for a title with custom semantics (for example,
// a hostname with a tooltip). Leading is rendered before the title, Metadata
// after it; action buttons stay at the trailing edge. Use compact for dense rows.
type ListHeaderOptions struct {
	Title             string
	TitleContent      func()
	Leading, Metadata func()
	Actions           func()
	Compact           bool
}

func ListItemHeader(o ListHeaderOptions) ui.Element {
	gap := GapField
	if o.Compact {
		gap = GapInline
	}
	return ui.Row().Style(s.Gap(gap), s.Align(s.Center), s.Wrap(true)).Children(func() {
		if o.Leading != nil {
			o.Leading()
		}
		if o.TitleContent != nil {
			o.TitleContent()
		} else if o.Title != "" {
			ListItemTitle(o.Title)
		}
		if o.Metadata != nil {
			o.Metadata()
		}
		if o.Actions != nil {
			ui.Spacer()
			o.Actions()
		}
	})
}

func ListItemTitle(text string) ui.Element {
	return TitleText(text, TitleItem).Style(s.FontWeight(600), s.SingleLine(true), s.MinWidth(0)).TooltipTruncated()
}

func ListItemCard(key any, header ListHeaderOptions, body func()) ui.Element {
	return ListRow(key, func() {
		ListItemHeader(header)
		if body != nil {
			body()
		}
	})
}

// ListRow gives management items a larger inset than compact tool cards.
func ListRow(key any, build func()) ui.Element {
	return RowCard(key, PadList, RadiusCard, build).Style(s.Padding(GapSection, PadList), s.MinWidth(0), s.NoShrink(true))
}

// SummaryRow keeps the name and supporting text together, aligns comparable
// fields in the middle and wraps trailing controls as a group on narrow panes.
func SummaryRow(key any, o ListHeaderOptions, detail, fields func()) ui.Element {
	return ListRow(key, func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.GapX(PadList), s.GapY(GapField)).Children(func() {
			actions := o.Actions
			o.Actions = nil
			ui.Column().Style(s.Basis(270), s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Grow(1), s.Gap(GapInline)).Children(func() {
				ListItemHeader(o)
				if detail != nil {
					detail()
				}
			})
			if fields != nil {
				ui.Row().Style(s.Gap(PadList), s.Align(s.Center), s.MaxWidth(s.Percent(100)), s.Wrap(true)).Children(fields)
			}
			if actions != nil {
				ui.Row().Style(s.Gap(GapTight), s.Align(s.Center), s.MaxWidth(s.Percent(100)), s.Wrap(true)).Children(actions)
			}
		})
	})
}

// EllipsisOptions exposes the presentation choices that vary across pages.
// Text remains visible and single-line; the full text is available on hover.
// Tooltip overrides the default full text when an action needs its own hint.
type EllipsisOptions struct {
	Size          float32
	Ink           []s.Color
	Font, Tooltip string
	Selectable    bool
}

func EllipsisText(text string, o EllipsisOptions) ui.Element {
	if o.Size <= 0 {
		o.Size = FontSmall
	}
	label := ui.Text(text).Style(s.FontSize(o.Size), s.TextColor(SecondaryInk(o.Ink)), s.SingleLine(true))
	if o.Font != "" {
		label.Style(s.Font(o.Font))
	}
	if o.Selectable {
		label.Selectable()
	}
	return OverflowTooltip(label, text, o.Tooltip)
}
