// SPDX-License-Identifier: GPL-3.0-only
package diagnostics

import "golang.org/x/sys/windows"

func downloadDirectory() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
}
