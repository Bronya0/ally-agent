// SPDX-License-Identifier: GPL-3.0-only
package app

import "golang.org/x/sys/windows"

func renameExplorerExclusive(src, dst string) error {
	from, err := windows.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, 0)
}
