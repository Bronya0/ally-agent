// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func grepModelNextOffset(t *testing.T, output string) int {
	t.Helper()
	match := regexp.MustCompile(` next-offset="(\d+)"`).FindStringSubmatch(output)
	if match == nil {
		return 0
	}
	next, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestGrepPathBudgetKeepsUnseenGroupsReachable(t *testing.T) {
	for _, offset := range []int{0, 75} {
		for _, hasMore := range []bool{false, true} {
			t.Run(fmt.Sprintf("offset=%d/more=%v", offset, hasMore), func(t *testing.T) {
				r := GrepResult{Mode: "lines", Offset: offset, MatchedLines: offset + 200, Hits: offset + 200, Files: 200}
				if hasMore {
					r.NextOffset = offset + 200
					r.Truncated = true
				}
				for i := 0; i < 200; i++ {
					r.LineHits = append(r.LineHits, GrepFileMatch{Path: strings.Repeat("目录/", 30) + fmt.Sprintf("%03d.go", i), Lines: []int{1}, Texts: []string{"hit"}})
				}
				got := renderGrepResultForModel(r)
				shown, pathBytes := 0, 0
				for _, hit := range r.LineHits {
					if strings.Contains(got, hit.Path+"\n  1: hit") {
						shown++
						pathBytes += len(hit.Path) + 1
					}
				}
				if shown == 0 || shown >= 200 || pathBytes > maxModelGrepPathBytes {
					t.Fatalf("expected a bounded prefix of paths: shown=%d bytes=%d", shown, pathBytes)
				}
				if grepModelNextOffset(t, got) != offset+shown || !strings.Contains(got, "path byte budget reached") {
					t.Fatalf("continuation must resume at the first unseen match, including final pages: %s", got[:min(len(got), 200)])
				}
			})
		}
	}
}

func TestGrepFlatPathBudgetPagesWithoutSkippingLines(t *testing.T) {
	path := " " + strings.Repeat("x", 1000) + ".go"
	offset := 0
	for offset < 200 {
		hit := GrepFileMatch{Path: path}
		for n := offset + 1; n <= 200; n++ {
			hit.Lines = append(hit.Lines, n)
			hit.Texts = append(hit.Texts, "hit")
		}
		got := renderGrepResultForModel(GrepResult{Mode: "lines", Offset: offset, LineHits: []GrepFileMatch{hit}, MatchedLines: 200, Hits: 200, Files: 1})
		shown := 0
		for _, row := range strings.Split(got, "\n") {
			if strings.HasPrefix(row, path+":") {
				shown++
				if row != fmt.Sprintf("%s:%d: hit", path, offset+shown) {
					t.Fatal("flat rows skipped or duplicated a line")
				}
			}
		}
		if shown == 0 || shown*(len(path)+1) > maxModelGrepPathBytes {
			t.Fatalf("repeated flat paths must share the same byte budget: shown=%d", shown)
		}
		offset += shown
		next := grepModelNextOffset(t, got)
		if (offset < 200 && next != offset) || (offset == 200 && next != 0) {
			t.Fatalf("bad continuation after line %d: next=%d", offset, next)
		}
	}
}

func TestGrepOversizedPathStillMakesProgress(t *testing.T) {
	path := strings.Repeat("界", maxModelGrepPathBytes/3+10) + ".go"
	r := GrepResult{Mode: "lines", LineHits: []GrepFileMatch{{Path: path, Lines: []int{1}}, {Path: "b.go", Lines: []int{2}}}, MatchedLines: 2, Hits: 2, Files: 2}
	got := renderGrepResultForModel(r)
	if !strings.Contains(got, path) || grepModelNextOffset(t, got) != 1 || !strings.Contains(got, "oversized path retained intact") {
		t.Fatal("a single oversize path must remain usable and cannot produce a non-advancing page")
	}
}

func TestCommandLogGuidanceUsesMetadataWithoutPollutingCard(t *testing.T) {
	r := CommandResult{Output: "actual command output", OutputFilePath: "logs/a</ally-command>.log", OutputFileBytes: 100}
	got := renderCommandResultForModel(r)
	if !strings.Contains(got, `full="`) || !strings.Contains(got, r.OutputFilePath) {
		t.Fatal("model-only guidance needs the log metadata and a safe block boundary")
	}
	if r.Output != "actual command output" {
		t.Fatal("rendering must not alter the command card output")
	}
}
