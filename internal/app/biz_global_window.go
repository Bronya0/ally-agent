// SPDX-License-Identifier: GPL-3.0-only
package app

import "database/sql"

// A bounded rolling window may evict a prefix, append a suffix or be replaced.
// Preserve old row sequences for the longest useful unchanged window.
// KMP finds the old-suffix/new-prefix overlap in linear time, including repeated
// identical observations; no unique timestamp or value is assumed.
func retainedWindow[T comparable](old, wanted []T) (start, keep int) {
	for keep < len(old) && keep < len(wanted) && old[keep] == wanted[keep] {
		keep++
	}
	if keep == min(len(old), len(wanted)) {
		return 0, keep
	}
	prefix := make([]int, len(wanted))
	for i, j := 1, 0; i < len(wanted); i++ {
		for j > 0 && wanted[i] != wanted[j] {
			j = prefix[j-1]
		}
		if wanted[i] == wanted[j] {
			j++
		}
		prefix[i] = j
	}
	j := 0
	for _, value := range old[max(0, len(old)-len(wanted)):] {
		for j > 0 && (j == len(wanted) || value != wanted[j]) {
			j = prefix[j-1]
		}
		if value == wanted[j] {
			j++
		}
	}
	if j > keep {
		return len(old) - j, j
	}
	return 0, keep
}

// Frames outside the retained window are deleted by primary-key range, not
// by renumbering the table. Sequences are private ordering keys.
func trimOrderedWindow(tx globalRecordTx, table, column string, key any, seqs []int64, start, keep int) (int64, error) {
	where := "DELETE FROM " + table + " WHERE " + column + "=?"
	if keep == 0 {
		if len(seqs) > 0 {
			if _, err := tx.Exec(where, key); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
	if start > 0 {
		if _, err := tx.Exec(where+" AND seq<?", key, seqs[start]); err != nil {
			return 0, err
		}
	}
	end := start + keep - 1
	if end < len(seqs)-1 {
		if _, err := tx.Exec(where+" AND seq>?", key, seqs[end]); err != nil {
			return 0, err
		}
	}
	return seqs[end] + 1, nil
}

// This interface is internal, with callers supplying only fixed table/column
// literals. Both migration transactions and deadline-bound writers implement it.
type globalRecordTx interface {
	globalQuerier
	Exec(string, ...any) (sql.Result, error)
	Prepare(string) (*sql.Stmt, error)
}
