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
	"strconv"
)

// FormatDurationMS renders a duration as whole seconds for anything a person
// reads: tool cards, sub-agent progress summaries, proxy and SSH checks, and
// scheduled-task summaries. Sub-second work reads "<1s" instead of a
// millisecond count, and a rounded minute rolls over rather than showing
// "60s". The desktop's fmtDur delegates here, so one number never reads "3.4s"
// in one place and "3400ms" in another.
func FormatDurationMS(ms int64) string {
	switch {
	case ms <= 0:
		return ""
	case ms < 1000:
		return "<1s"
	}
	secs := ms / 1000
	if ms%1000 >= 500 {
		secs++
	}
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return fmt.Sprintf("%dm%02ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%dh%02dm%02ds", secs/3600, (secs/60)%60, secs%60)
}

// compactTokenCount renders a token count the way a person reads one: exact
// below a thousand, one decimal K or M above. A long session is mostly small
// results, and rounding every one of them to 0.0K would erase the ranking the
// hint is built on. A value that would round to 1000.0K is shown as M instead
// of spilling into a fourth digit.
func compactTokenCount(tokens int) string {
	if tokens < 1000 {
		return strconv.Itoa(tokens)
	}
	k := float64(tokens) / 1000
	if k >= 999.95 {
		return fmt.Sprintf("%.1fM", k/1000)
	}
	return fmt.Sprintf("%.1fK", k)
}
