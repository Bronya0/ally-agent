package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MetricCardOptions defines a dashboard summary without constraining the data
// model or value format. HeaderRight, Value and Details render the caller's
// existing accessible elements, so tooltips and dynamic values are preserved.
type MetricCardOptions struct {
	Key         any
	Title, Unit string
	Basis       float32
	Ink         []s.Color
	HeaderRight func()
	Value       func()
	Details     func()
}

func MetricCard(o MetricCardOptions) ui.Element {
	if o.Basis <= 0 {
		o.Basis = 240
	}
	return GridCard(o.Key, o.Basis, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			SectionTitle(o.Title)
			if o.HeaderRight != nil {
				ui.Spacer()
				o.HeaderRight()
			}
		})
		if o.Value != nil {
			ui.Row().Style(s.Gap(GapField), s.Align(s.Baseline)).Children(func() {
				o.Value()
				FieldNote(o.Unit, o.Ink...)
			})
		}
		if o.Details != nil {
			o.Details()
		}
	})
}

// MetricValue gives a formatted, selectable or tooltip-enabled value the
// dashboard's primary emphasis without forcing it into a plain string.
func MetricValue(value ui.Element) ui.Element {
	return value.Style(s.FontSize(FontDisplay), s.FontWeight(600), s.LetterSpacing(-0.6))
}

// MetricDetails groups several compact label/value pairs onto wrapping rows.
func MetricDetails(build func()) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.Gap(GapSection), s.Wrap(true)).Children(build)
}

func MetricPair(label string, value func(), ink ...s.Color) ui.Element {
	return ui.Row().Style(s.Gap(GapTight)).Children(func() {
		FieldNote(label, ink...)
		value()
	})
}

// MetricProgress displays the caption and percentage above a thin native
// meter. Formatting and tooltip content remain owned by the caller.
func MetricProgress(key any, label, detail, accessibleLabel, tooltip string, ratio float64, ink ...s.Color) {
	ui.Row().Style(s.Width(s.Fill)).Children(func() {
		FieldNote(label, ink...)
		ui.Spacer()
		FieldNote(detail, ink...)
	})
	Tooltip(Meter(ratio, 0, 1, nil).Key(key).Style(s.Width(s.Fill), s.Height(5)).Label(accessibleLabel), tooltip)
}

func LegendSwatch(label string, color s.Color, ink ...s.Color) ui.Element {
	return ui.Row().Style(s.Gap(GapTight), s.Align(s.Center)).Children(func() {
		LegendMarker(color)
		FieldNote(label, ink...)
	})
}

func LegendMarker(color s.Color) ui.Element {
	return ui.Box().Style(s.Width(8), s.Height(8), s.NoShrink(true), s.Radius(2), s.Background(color))
}
