package desktop

import (
	"slices"
	"testing"
)

func TestFilterWorkspaceHistory(t *testing.T) {
	roots := []string{
		"/Work/Projects/Editor",
		"/Archive/Tools",
		"/Personal/editor",
		"/Work/Projects/Server",
		"/Users/test/Desktop/asr",
		"/Users/test/Desktop/Desktop",
		"/Users/test/Desktop/工作",
	}
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			name: "empty query returns all",
			want: roots,
		},
		{
			name:  "whitespace query returns all",
			query: " \t\n ",
			want:  roots,
		},
		{
			name:  "trimmed case insensitive directory matches preserve order",
			query: " \tEdItOr\n ",
			want:  []string{roots[0], roots[2]},
		},
		{
			name:  "parent path does not match",
			query: "/WORK/projects",
		},
		{
			name:  "substring spanning path components does not match",
			query: "projects/ser",
		},
		{
			name:  "hidden Desktop parent does not match",
			query: "to",
			want:  []string{roots[0], roots[1], roots[2], roots[5]},
		},
		{
			name:  "Chinese directory name matches",
			query: "工作",
			want:  []string{roots[6]},
		},
		{
			name:  "no matches",
			query: "missing",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(roots)
			got := filterWorkspaceHistory(input, tt.query)
			if !slices.Equal(got, tt.want) {
				t.Errorf("filterWorkspaceHistory(%q, %q) = %q, want %q", roots, tt.query, got, tt.want)
			}
			if !slices.Equal(input, roots) {
				t.Errorf("filterWorkspaceHistory modified roots: got %q, want %q", input, roots)
			}
		})
	}
}
