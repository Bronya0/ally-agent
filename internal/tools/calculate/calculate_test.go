// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package calculate

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestEvaluateRejectsDeepNestingWithoutCrashing(t *testing.T) {
	for _, depth := range []int{300, 5000, 50000} {
		expr := strings.Repeat("sin(", depth) + "1" + strings.Repeat(")", depth)
		if _, err := Evaluate(Request{Expression: expr}); err == nil {
			t.Fatalf("nesting depth %d must be rejected", depth)
		}
	}
	parens := strings.Repeat("(", 5000) + "1" + strings.Repeat(")", 5000)
	if _, err := Evaluate(Request{Expression: parens}); err == nil {
		t.Fatal("deep parenthesis nesting must be rejected")
	}
}

func TestEvaluateExpressionLimitUsesTrimmedBytes(t *testing.T) {
	withinLimit := strings.Repeat(" ", MaxExpressionBytes) + "1"
	if _, err := Evaluate(Request{Expression: withinLimit}); err != nil {
		t.Fatalf("surrounding whitespace must not count against the input limit: %v", err)
	}
	overLimit := `"` + strings.Repeat("界", MaxExpressionBytes/3) + `"`
	if _, err := Evaluate(Request{Expression: overLimit}); err == nil || !strings.Contains(err.Error(), "UTF-8 bytes") {
		t.Fatalf("expected a byte-limit error for a multibyte expression, got %v", err)
	}
}

func TestEvaluateBasicExpressions(t *testing.T) {
	tests := []struct {
		expr     string
		wantVal  float64
		wantText string
	}{
		{"2 + 3 * sin(pi / 2)", 5, "5"},
		{"144 + 2^3", 152, "152"},
		{"2 ** 8", 256, "256"},
		{"sqrt(25) + cbrt(27)", 8, "8"},
		{"log10(1000) + ln(e)", 4, "4"},
		{"abs(-42)", 42, "42"},
		{"round(3.7) + floor(3.7) + ceil(3.2)", 11, "11"},
		{"min(10, 20, 5)", 5, "5"},
		{"max(10, 20, 5)", 20, "20"},
		{"sum([1, 2, 3, 4, 5])", 15, "15"},
		{"10 > 5 ? 100 : 200", 100, "100"},
		{"true && false", 0, "false"},
		{"10 % 3", 1, "1"},
	}

	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			res, err := Evaluate(Request{Expression: tc.expr})
			if err != nil {
				t.Fatalf("Evaluate(%q) failed: %v", tc.expr, err)
			}
			if res.Text != tc.wantText {
				t.Errorf("Evaluate(%q) text = %q, want %q", tc.expr, res.Text, tc.wantText)
			}
			if res.Value != tc.wantVal {
				t.Errorf("Evaluate(%q) value = %v, want %v", tc.expr, res.Value, tc.wantVal)
			}
		})
	}
}

func TestEvaluateErrors(t *testing.T) {
	invalid := []string{
		"",
		"   ",
		"1 / 0",
		`sqrt("4")`,
		"pow(2, false)",
		"invalid syntax +++",
		"unknownFunc(123)",
	}

	for _, expr := range invalid {
		t.Run("err_"+expr, func(t *testing.T) {
			if _, err := Evaluate(Request{Expression: expr}); err == nil {
				t.Fatalf("Evaluate(%q) must fail", expr)
			}
		})
	}
}

// A `^` inside a string literal is data, not an operator: the expression must be
// compiled exactly as written. Rewriting it to `**` used to corrupt strings,
// length checks and regex anchors.
func TestEvaluateKeepsCaretInsideStrings(t *testing.T) {
	tests := []struct {
		expr     string
		wantText string
	}{
		{`"^abc"`, "^abc"},
		{`len("^abc")`, "4"},
		{`"a^b" == "a**b"`, "false"},
		{`"abc" matches "^a"`, "true"},
		{`"http://x"`, "http://x"},
		{`144 + 2^3`, "152"},
	}

	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			res, err := Evaluate(Request{Expression: tc.expr})
			if err != nil {
				t.Fatalf("Evaluate(%q) failed: %v", tc.expr, err)
			}
			if res.Text != tc.wantText {
				t.Errorf("Evaluate(%q) text = %q, want %q", tc.expr, res.Text, tc.wantText)
			}
		})
	}
}

// `//` is a comment in the expression language, so the part it covers takes no
// part in the calculation. Such input must fail loudly instead, wherever the
// comment sits.
func TestEvaluateRejectsCommentsThatWouldEatTheExpression(t *testing.T) {
	rejected := []string{
		`13 // 5`,
		`1 + 1 // 2`,
		`(7//2)*100 + (7%2)`,
		`7 /* 2`,
		"7 // 2\n+ 1",
		`1 /* c */ + 2`,
	}

	for _, expr := range rejected {
		_, err := Evaluate(Request{Expression: expr})
		if err == nil {
			t.Fatalf("Evaluate(%q) must fail instead of ignoring part of the input", expr)
		}
		if !strings.Contains(err.Error(), "comment") {
			t.Errorf("Evaluate(%q) error = %v, want it to name the comment", expr, err)
		}
	}

	kept := []struct {
		expr     string
		wantText string
	}{
		{`13 / 5`, "2.6"},
		{`floor(13 / 5)`, "2"},
		{`"a//b"`, "a//b"},
		{`"http://x" + "/* y */"`, "http://x/* y */"},
		{`"中文 // 注释"`, "中文 // 注释"},
	}

	for _, tc := range kept {
		t.Run("kept_"+tc.expr, func(t *testing.T) {
			res, err := Evaluate(Request{Expression: tc.expr})
			if err != nil {
				t.Fatalf("Evaluate(%q) failed: %v", tc.expr, err)
			}
			if res.Text != tc.wantText {
				t.Errorf("Evaluate(%q) text = %q, want %q", tc.expr, res.Text, tc.wantText)
			}
		})
	}
}

func TestEvaluateIntegerBoundary(t *testing.T) {
	maxLiteral := strconv.FormatInt(math.MaxInt64, 10)

	res, err := Evaluate(Request{Expression: maxLiteral})
	if err != nil {
		t.Fatalf("Evaluate(%q) failed: %v", maxLiteral, err)
	}
	if res.Text != maxLiteral {
		t.Errorf("Evaluate(%q) text = %q, want the exact bound", maxLiteral, res.Text)
	}

	if _, err := Evaluate(Request{Expression: maxLiteral + " + 1"}); err == nil || !strings.Contains(err.Error(), "integer overflow") {
		t.Fatalf("integer overflow must fail explicitly: %v", err)
	}

	res, err = Evaluate(Request{Expression: maxLiteral + " + 1.0"})
	if err != nil {
		t.Fatalf("a decimal operand must evaluate in floating point: %v", err)
	}
	if res.Text != "9.223372036854776e+18" {
		t.Errorf("decimal escape hatch = %q, want 9.223372036854776e+18", res.Text)
	}
}

func TestEvaluateRejectsIntegerOverflow(t *testing.T) {
	for _, expression := range []string{
		"9999999999 * 9999999999",
		"let x = 9999999999; x * x",
		"(9999999999 * 9999999999) - (9999999999 * 9999999999)",
		"-9223372036854775807 - 2",
		"(-9223372036854775807 - 1) * -1",
		"-(-9223372036854775807 - 1)",
		"abs(-9223372036854775807 - 1)",
		"sum([9223372036854775807, 1])",
		"sqrt(9223372036854775807 + 1)",
		"sum([9223372036854775807, 1], #)",
		"reduce([9223372036854775807, 1], #acc + #, 0)",
		"map([9999999999], # * #)[0]",
	} {
		t.Run(expression, func(t *testing.T) {
			if _, err := Evaluate(Request{Expression: expression}); err == nil || !strings.Contains(err.Error(), "integer overflow") {
				t.Fatalf("expected overflow error, got %v", err)
			}
		})
	}
}

func TestEvaluateCheckedArithmeticPreservesValidExpressions(t *testing.T) {
	for _, tc := range []struct{ expression, want string }{
		{"9999999999.0 * 9999999999.0", "9.999999998e+19"},
		{"3037000499 * 3037000499", "9223372030926249001"},
		{"-9223372036854775807 - 1", "-9223372036854775808"},
		{"9007199254740993 + 2", "9007199254740995"},
		{"sqrt(4 * 4)", "4"},
		{"sqrt(abs(-9))", "3"},
		{"let x = 9; sqrt(x)", "3"},
		{"sqrt(sum([1, 3]))", "2"},
		{"sqrt(9007199254740993 - 9007199254740992)", "1"},
		{"pow(sum([1, 2]), abs(-2))", "9"},
		{"atan2(0, abs(-1))", "0"},
		{"pow(1.5, 2)", "2.25"},
		{"pow(2 + 1, 2)", "9"},
		{"abs(-3.5)", "3.5"},
		{"sum([])", "0"},
		{"sum([1.5, 2.5])", "4"},
		{"sum([1, 2, 3], # * 2)", "12"},
		{"sum([[1, 2], [3]], sum(#))", "6"},
		{`"a" + "b"`, "ab"},
		{"false ? 9999999999 * 9999999999 : 1", "1"},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			result, err := Evaluate(Request{Expression: tc.expression})
			if err != nil || result.Text != tc.want {
				t.Fatalf("got %q, %v; want %q", result.Text, err, tc.want)
			}
		})
	}
	for _, expression := range []string{"sum()", "sum(1)", "sum([1], #, 0)", "abs()", "abs(1, 2)"} {
		if _, err := Evaluate(Request{Expression: expression}); err == nil {
			t.Fatalf("invalid expression %q must fail", expression)
		}
	}
}

func TestEvaluateAllowsParenthesesInsideQuotedText(t *testing.T) {
	text := strings.Repeat("(", 101)
	result, err := Evaluate(Request{Expression: "len(" + strconv.Quote(text) + ")"})
	if err != nil || result.Text != "101" {
		t.Fatalf("len of quoted text: result=%+v error=%v", result, err)
	}
}
