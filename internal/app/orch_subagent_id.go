// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	subagentIDWatermarkFile = ".subagent-id-sequence"
	subagentIDRangeSize     = 64
)

type subagentIDSequence struct {
	mu               sync.Mutex
	issued, reserved uint64
}

// Child IDs live in tool receipts and notices after the worker itself is
// pruned. Reserve the upper bound durably before exposing any ID in the
// range, so a resumed session never mistakes a new child for an older one.
// The runtime lock already excludes other hosts using this data directory.
func (a *App) mintSubagentID() (string, error) {
	seq := &a.subagentIDs
	seq.mu.Lock()
	defer seq.mu.Unlock()

	if seq.issued == seq.reserved {
		file := filepath.Join(a.AppDataDir(), subagentIDWatermarkFile)
		highest := seq.reserved
		if highest == 0 {
			stored, err := os.ReadFile(file)
			switch {
			case err == nil:
				highest, err = strconv.ParseUint(strings.TrimSpace(string(stored)), 10, 64)
				if err != nil || highest == 0 {
					return "", errors.New("invalid saved subagent ID sequence; restore the sequence before delegating")
				}
			case !errors.Is(err, os.ErrNotExist):
				return "", fmt.Errorf("read subagent ID sequence: %w", err)
			}
		}
		if highest > math.MaxUint64-subagentIDRangeSize {
			return "", errors.New("subagent ID sequence exhausted")
		}
		reserved := highest + subagentIDRangeSize
		// Sync the temporary contents before replacement. IDs in an unused
		// tail may be skipped on restart but must never be reissued.
		if err := writeAtomicBytesWithSync(file, []byte(strconv.FormatUint(reserved, 10)+"\n"), 0o600, true); err != nil {
			return "", fmt.Errorf("reserve subagent IDs: %w", err)
		}
		seq.issued, seq.reserved = highest, reserved
	}
	seq.issued++
	// A uint64 needs at most 13 base-36 digits. Even with the prefix,
	// generated IDs remain disjoint from the old 16-character hex IDs.
	return "a" + strconv.FormatUint(seq.issued, 36), nil
}
