// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

// The receipt counts what was actually replaced, which is not always what the
// model asked for, so a finished card has to read it instead of the arguments.
func TestMicrocompactClearedCountPrefersTheReceipt(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]any
		args map[string]any
		want int
	}{
		{
			name: "receipt wins over the request",
			m:    map[string]any{"body": "// micro_compact | cleared=11 | turns=11 | freed=42979 | context=20155"},
			args: map[string]any{"trims": []any{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
			want: 11,
		},
		{
			name: "a refused call reports nothing cleared",
			m:    map[string]any{"body": `// micro_compact | cleared=0 | note="nothing cleared: 3 of 10 results since the last clear, 7 more needed"`},
			args: map[string]any{"trims": []any{1, 2, 3}},
			want: 0,
		},
		{
			name: "a running call counts its own request",
			m:    map[string]any{},
			args: map[string]any{"trims": []any{1, 2, 3}},
			want: 3,
		},
		{
			name: "a half-streamed request shows no count",
			m:    map[string]any{},
			args: map[string]any{"trims": []any{1}, "_raw": `{"trims":[{"id":"call_`},
			want: 0,
		},
	}
	for _, tc := range cases {
		if got := microcompactClearedCount(tc.m, tc.args); got != tc.want {
			t.Fatalf("%s: count = %d, want %d", tc.name, got, tc.want)
		}
	}
}
