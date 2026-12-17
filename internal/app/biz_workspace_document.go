// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"

	"ally-dev/internal/documentpreview"
	toolerrors "ally-dev/internal/tools/shared"
	"ally-dev/locales"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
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

// ReadNativeWorkspaceImage uses the same workspace path checks as the editor.
func (a *App) ReadNativeWorkspaceImage(req WorkspacePathRequest) ([]byte, error) {
	path, err := a.resolveWorkspacePreviewPath(req)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, workspaceEditorMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > workspaceEditorMaxBytes {
		return nil, fmt.Errorf("%s", locales.Text("图片超过 16 MiB 预览限制"))
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf(locales.Text("无法读取图片：%w"), err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40000000 {
		return nil, fmt.Errorf("%s", locales.Text("图片尺寸过大，无法预览"))
	}
	return data, nil
}
