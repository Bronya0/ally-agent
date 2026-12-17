// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var sheetBuiltinFormat = map[int]string{
	1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00", 5: "$#,##0", 6: "$#,##0", 7: "$#,##0.00", 8: "$#,##0.00",
	9: "0%", 10: "0.00%", 11: "0.00E+00", 14: "m/d/yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy",
	18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm",
	27: "yyyy/m/d", 30: "m/d/yy", 31: "yyyy年m月d日", 32: "h时mm分", 33: "h时mm分ss秒", 34: "yyyy年m月", 35: "m月d日",
	37: "#,##0;(#,##0)", 38: "#,##0;(#,##0)", 39: "#,##0.00;(#,##0.00)", 40: "#,##0.00;(#,##0.00)",
	45: "mm:ss", 46: "[h]:mm:ss", 57: "yyyy年m月", 58: "m月d日",
}

var (
	sheetConditions      = regexp.MustCompile(`\[[<=>]|\[\$[^-]`)
	sheetElapsedToken    = regexp.MustCompile(`(?i)\[(?:hh?|mm?|ss?)\]`)
	sheetFormatLiteral   = regexp.MustCompile(`"[^"]*"|\\.`)
	sheetDateToken       = regexp.MustCompile(`(?i)` + sheetFormatLiteral.String() + `|AM/PM|\[h\]|y{2,4}|m{1,4}|d{1,4}|hh?|ss?`)
	sheetFormatDirective = regexp.MustCompile(`\[[^]]*\]|_.|\*.`)
	sheetNumberMask      = regexp.MustCompile(`[0#,]+(?:\.[0#]+)?`)
)

// Keep byte offsets into the original mask, including for non-ASCII literals.
// Quoted text and escaped characters are data, not separators or placeholders.
func sheetFormatSyntax(code string) string {
	if !strings.ContainsAny(code, `"\`) {
		return code
	}
	return sheetFormatLiteral.ReplaceAllStringFunc(code, func(s string) string {
		return strings.Repeat(" ", len(s))
	})
}

func sheetUnquote(token string) string {
	if token[0] == '"' {
		return token[1 : len(token)-1]
	}
	return token[1:]
}

// Preview the common display formats without an evaluator. Prefer the cached
// literal to guessing what a conditional, fractional or unfamiliar mask means.
func sheetNumber(raw, code string, epoch1904 bool) string {
	if code == "" || code == "General" || code == "@" || len(raw) > 64 {
		return raw
	}
	v, err := strconv.ParseFloat(raw, 64)
	syntax := sheetFormatSyntax(code)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || sheetConditions.MatchString(syntax) {
		return raw
	}
	positive, rest, hasNegative := strings.Cut(syntax, ";")
	start := 0
	syntax = positive
	if v < 0 && hasNegative {
		start = len(positive) + 1
		syntax, _, _ = strings.Cut(rest, ";")
		v = -v
	} else if v == 0 {
		if negative, zero, ok := strings.Cut(rest, ";"); ok {
			start = len(positive) + len(negative) + 2
			syntax, _, _ = strings.Cut(zero, ";")
		}
	}
	mask := code[start : start+len(syntax)]
	// An explicitly empty number section hides that value. This is different
	// from an absent format, which displays the original number.
	if mask == "" {
		return ""
	}
	// Bracketed time units count elapsed days too. Handle them before
	// stripping directives, or "[h]:mm" turns into a calendar month.
	if strings.Contains(syntax, "[") && sheetElapsedToken.MatchString(syntax) {
		if v < 0 || v > 3000000 {
			return raw
		}
		seconds := int64(math.Round(v * 86400))
		switch strings.ToLower(mask) {
		case "[h]:mm:ss":
			return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
		case "[h]:mm":
			minutes := int64(math.Round(v * 1440))
			return fmt.Sprintf("%d:%02d", minutes/60, minutes%60)
		case "[m]:ss":
			return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
		default:
			return raw
		}
	}
	if strings.ContainsAny(syntax, "[_*") {
		var clean strings.Builder
		last := 0
		for _, span := range sheetFormatDirective.FindAllStringIndex(syntax, -1) {
			clean.WriteString(mask[last:span[0]])
			last = span[1]
		}
		clean.WriteString(mask[last:])
		mask = clean.String()
		syntax = sheetFormatSyntax(mask)
	}
	if !strings.ContainsAny(syntax, "0#?") && strings.ContainsAny(syntax, "YyMmDdHhSs") {
		if v < 0 || v > 3000000 || strings.IndexFunc(sheetDateToken.ReplaceAllString(mask, ""), asciiLetter) >= 0 {
			return raw
		}
		return sheetDate(v, mask, syntax, epoch1904)
	}
	if strings.EqualFold(mask, "0.00E+00") {
		return strconv.FormatFloat(v, 'E', 2, 64)
	}
	idx := sheetNumberMask.FindStringIndex(syntax)
	if idx == nil || math.Abs(v) > 1e20 || strings.ContainsAny(syntax, "?/@") || sheetNumberMask.MatchString(syntax[idx[1]:]) || strings.IndexFunc(syntax, asciiLetter) >= 0 {
		return raw
	}
	pattern := mask[idx[0]:idx[1]]
	if strings.HasSuffix(pattern, ",") {
		return raw
	}
	left, precision, _ := strings.Cut(pattern, ".")
	if len(precision) > 12 {
		return raw
	}
	// Round the cached decimal, not its nearest binary float. Excel rounds
	// half away from zero, including percentages such as 12.5% shown as 13%.
	var value big.Rat
	if v != 0 {
		if _, ok := value.SetString(raw); !ok {
			return raw
		}
		value.Abs(&value)
	}
	if strings.Contains(syntax, "%") {
		value.Mul(&value, big.NewRat(100, 1))
	}
	text := value.FloatString(len(precision))
	whole, fraction, _ := strings.Cut(text, ".")
	if padding := strings.Count(left, "0") - len(whole); padding > 0 {
		whole = strings.Repeat("0", padding) + whole
	}
	if strings.Contains(left, ",") {
		for i := len(whole) - 3; i > 0; i -= 3 {
			whole = whole[:i] + "," + whole[i:]
		}
	}
	for len(fraction) > 0 && precision[len(fraction)-1] == '#' && strings.HasSuffix(fraction, "0") {
		fraction = fraction[:len(fraction)-1]
	}
	if fraction != "" {
		whole += "." + fraction
	}
	text = mask[:idx[0]] + whole + mask[idx[1]:]
	if mask != syntax {
		text = sheetFormatLiteral.ReplaceAllStringFunc(text, sheetUnquote)
	}
	if v < 0 {
		text = "-" + text
	}
	return text
}

func asciiLetter(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
}

func sheetDate(v float64, mask, syntax string, epoch1904 bool) string {
	base := time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	leapBug := !epoch1904 && int(v) == 60 // Excel emulates Lotus 1-2-3's fictitious 1900-02-29.
	if leapBug {
		v--
	}
	if epoch1904 {
		base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	} else if v >= 61 {
		v--
	}
	day := int(v)
	stamp := base.AddDate(0, 0, day).Add(time.Duration(math.Round((v-float64(day))*86400)) * time.Second)
	// Start with 12-hour tokens only if the format explicitly includes AM/PM.
	hour12 := strings.Contains(strings.ToUpper(syntax), "AM/PM")
	lower := strings.ToLower(syntax)
	minutes := strings.HasPrefix(lower, "mm:ss") || strings.HasPrefix(lower, "m:ss")
	return sheetDateToken.ReplaceAllStringFunc(mask, func(token string) string {
		part := strings.ToLower(token)
		// "m" after an hour is a minute, not every later month in the date.
		useMinutes := minutes
		if asciiLetter(rune(part[0])) {
			minutes = part == "h" || part == "hh"
		}
		switch part {
		case "yyyy":
			return stamp.Format("2006")
		case "yy":
			return stamp.Format("06")
		case "mmmm":
			return stamp.Format("January")
		case "mmm":
			return stamp.Format("Jan")
		case "mm", "m":
			if useMinutes {
				if len(token) == 1 {
					return strconv.Itoa(stamp.Minute())
				}
				return stamp.Format("04")
			}
			if len(token) == 1 {
				return stamp.Format("1")
			}
			return stamp.Format("01")
		case "d":
			if leapBug {
				return "29"
			}
			return stamp.Format("2")
		case "dd":
			if leapBug {
				return "29"
			}
			return stamp.Format("02")
		case "ddd":
			return stamp.Format("Mon")
		case "dddd":
			return stamp.Format("Monday")
		case "h", "hh":
			if hour12 {
				if len(token) == 1 {
					return stamp.Format("3")
				}
				return stamp.Format("03")
			}
			if len(token) == 1 {
				return strconv.Itoa(stamp.Hour())
			}
			return stamp.Format("15")
		case "s":
			return strconv.Itoa(stamp.Second())
		case "ss":
			return stamp.Format("05")
		case "am/pm":
			return stamp.Format("PM")
		}
		if token[0] == '"' || token[0] == '\\' {
			return sheetUnquote(token)
		}
		return token
	})
}
