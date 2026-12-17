// SPDX-License-Identifier: GPL-3.0-only
package app

import "golang.org/x/sys/unix"

func renameExplorerExclusive(src, dst string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_EXCL)
}
