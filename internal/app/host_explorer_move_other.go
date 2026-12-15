// SPDX-License-Identifier: GPL-3.0-only
//go:build !windows && !darwin && !linux

package app

import "errors"

func renameExplorerExclusive(src, dst string) error { return errors.ErrUnsupported }
