// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"
)

func TestToolDiffKeepsHeaderLikeCodeAndDoesNotCountNewlineNote(t *testing.T) {
	source := strings.Join([]string{
		"--- a/query.sql", "+++ b/query.sql", "@@ -7,2 +7,2 @@",
		"--- comment", "+++counter", " context",
		"@@ -11 +11 @@", "-old", `\ No newline at end of file`, "+new",
	}, "\n")
	rows := new(diffMemo).display(source)
	if len(rows) != 8 {
		t.Fatalf("rendered rows = %+v", rows)
	}
	expected := []diffDisplayLine{
		{text: "--- comment", number: 7, changed: true},
		{text: "+++counter", number: 7, changed: true},
		{text: " context", number: 8},
		{text: "-old", number: 11, changed: true},
		{text: `\ No newline at end of file`, metadata: true},
		{text: "+new", number: 11, changed: true},
	}
	got := rows[2:]
	if !slices.Equal(got, expected) {
		t.Fatalf("hunk rows = %+v, want %+v", got, expected)
	}
}
