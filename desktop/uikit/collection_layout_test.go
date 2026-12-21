package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFilterBarKeepsFocusAcrossResultRefresh(t *testing.T) {
	var query *ui.Signal[string]
	clicks := 0
	tt := chineseTester(func() {
		query = ui.NewSignal("")
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			FilterBar(FilterBarOptions{Key: "toolbar", Search: query, SearchKey: "query", SearchLabel: "Search catalog", Placeholder: "Search"}, nil, func() {
				Action("Refresh", ActionOptions{}).OnClick(func() { clicks++ })
			})
			ui.DynamicOn(query.Get, func(q string) {
				ListItemCard("result", ListHeaderOptions{Title: "Result " + q, Metadata: func() { ColorTag("active", TagOptions{Tone: Success, Small: true}) }}, nil)
			})
		})
	}, 550, 300)
	t.Cleanup(tt.Close)
	if err := tt.Click("Search catalog"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alpha")
	tt.Frame()
	if query.Peek() != "alpha" || !tt.HasText("Result alpha") {
		t.Fatalf("query did not update: %q", query.Peek())
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "Search catalog")
	if !ok || !field.Focused {
		t.Fatal("filter result refresh lost field focus")
	}
	tt.Type(" beta")
	if query.Peek() != "alpha beta" {
		t.Fatalf("typing after refresh = %q", query.Peek())
	}
	if err := tt.Click("Refresh"); err != nil || clicks != 1 {
		t.Fatalf("refresh action failed: err=%v clicks=%d", err, clicks)
	}
}

func TestListItemCardActionAndFormGridKeepLayout(t *testing.T) {
	var edit, otherValue string
	hits := 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ListItemCard("item", ListHeaderOptions{
				Title:    "Server",
				Metadata: func() { ColorTag("Online", TagOptions{Tone: Success, Small: true}) },
				Actions:  func() { Action("Edit", ActionOptions{}).OnClick(func() { hits++ }) },
			}, func() { EllipsisText("Server explanation", EllipsisOptions{}) })
			FormGrid("fields", func() {
				TextField(&edit, "name").Key("name-field").Label("Name")
				SelectField(&otherValue, []Option{{Value: "one", Label: "One"}}).Key("other-field").Label("Other")
			}, 2, 1)
		})
	}, 540, 300)
	t.Cleanup(tt.Close)
	if err := tt.Click("Edit"); err != nil || hits != 1 {
		t.Fatalf("action lost: err=%v hits=%d", err, hits)
	}
	name, nameOK := tt.Find("Name")
	other, otherOK := tt.Find("Other")
	if !nameOK || !otherOK || name.X >= other.X || name.W <= other.W || other.X+other.W > 541 {
		t.Fatalf("proportional grid missing or overflows: name=%+v other=%+v", name, other)
	}
	if err := tt.Click("Name"); err != nil {
		t.Fatal(err)
	}
	tt.Type("retained")
	if edit != "retained" {
		t.Fatalf("field edit=%q", edit)
	}
}
