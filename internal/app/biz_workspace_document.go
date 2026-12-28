// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"

	"ally-dev/internal/documentpreview"
	toolerrors "ally-dev/internal/tools/shared"
)

func (a *App) resolveWorkspacePreviewPath(req WorkspacePathRequest) (string, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return "", err
	}
	return resolveReadPath(cfg, req.Path)
}

// ReadWorkspaceOfficeHTML resolves the file within the current workspace before
// giving a local path to the offline renderer.
func (a *App) ReadWorkspaceOfficeHTML(ctx context.Context, req WorkspacePathRequest) (string, error) {
	resolved, err := a.resolveWorkspacePreviewPath(req)
	if err != nil {
		return "", err
	}
	if documentpreview.Supported(req.Path) {
		return documentpreview.LoadWordHTML(ctx, resolved)
	}
	return documentpreview.LoadSpreadsheetHTML(ctx, resolved)
}

// These are expected editor limitations, not failed user operations. Keep the
// model/tool error envelope intact and classify only at the desktop boundary.
func WorkspaceFilePreviewNote(err error) string {
	switch toolerrors.Code(err) {
	case "E_BINARY_FILE":
		return "此文件以属性方式查看，可使用系统应用打开。"
	case "E_FILE_TOO_LARGE":
		return "文件较大，已显示属性，可使用系统应用打开。"
	case "E_NOT_REGULAR_FILE", "E_IS_DIRECTORY":
		return "此路径以属性方式查看。"
	}
	return ""
}
