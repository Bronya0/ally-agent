// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"errors"
	"os"
	"path/filepath"
	"strings"

	backend "ally-dev/internal/app"
)

type workspaceFileKind uint8

const (
	workspaceFileText workspaceFileKind = iota
	workspaceFileMarkdown
	workspaceFileHTML
	workspaceFileImage
	workspaceFileSVG
	workspaceFileAudio
	workspaceFileVideo
	workspaceFilePDF
	workspaceFileOffice
	workspaceFileProperties
)

// Keep file-extension routing in one place.
var workspaceFileKindsByExtension = map[string]workspaceFileKind{
	".md": workspaceFileMarkdown, ".markdown": workspaceFileMarkdown,
	".html": workspaceFileHTML, ".htm": workspaceFileHTML,
	".png": workspaceFileImage, ".jpg": workspaceFileImage, ".jpeg": workspaceFileImage,
	".gif": workspaceFileImage, ".webp": workspaceFileImage, ".bmp": workspaceFileImage,
	".ico": workspaceFileImage, ".svg": workspaceFileSVG,
	".mp3": workspaceFileAudio, ".wav": workspaceFileAudio, ".m4a": workspaceFileAudio,
	".aac": workspaceFileAudio, ".flac": workspaceFileAudio, ".ogg": workspaceFileAudio,
	".oga": workspaceFileAudio, ".opus": workspaceFileAudio,
	".mp4": workspaceFileVideo, ".m4v": workspaceFileVideo, ".mov": workspaceFileVideo,
	".webm": workspaceFileVideo, ".ogv": workspaceFileVideo,
	".pdf": workspaceFilePDF,
	".doc": workspaceFileProperties, ".xls": workspaceFileProperties, ".xlsm": workspaceFileProperties,
	".docx": workspaceFileOffice, ".xlsx": workspaceFileOffice,
	".ppt": workspaceFileProperties, ".pptx": workspaceFileProperties,
	".zip": workspaceFileProperties, ".7z": workspaceFileProperties,
	".rar": workspaceFileProperties, ".gz": workspaceFileProperties,
	".tar": workspaceFileProperties, ".exe": workspaceFileProperties,
	".dll": workspaceFileProperties, ".bin": workspaceFileProperties,
	".avi": workspaceFileProperties, ".mkv": workspaceFileProperties,
	".wmv": workspaceFileProperties, ".flv": workspaceFileProperties,
}

func workspaceFileKindForPath(name string) workspaceFileKind {
	if kind, ok := workspaceFileKindsByExtension[strings.ToLower(filepath.Ext(name))]; ok {
		return kind
	}
	return workspaceFileText
}

// Media kinds drawn by the built-in player. SVG stays out: the loopback media
// server does not serve it.
func (kind workspaceFileKind) hasMediaPlayer() bool {
	return kind == workspaceFileImage || kind == workspaceFileAudio || kind == workspaceFileVideo
}

func (kind workspaceFileKind) isDirectWebViewFile() bool {
	return kind == workspaceFileImage || kind == workspaceFileAudio || kind == workspaceFileVideo || kind == workspaceFilePDF
}

func (kind workspaceFileKind) isPreviewOnly() bool {
	return kind.isDirectWebViewFile() || kind == workspaceFileSVG || kind.isOfficeDocument()
}

func (kind workspaceFileKind) isOfficeDocument() bool {
	return kind == workspaceFileOffice
}

// Office documents use the same embedded slot as other WebView previews.
func (kind workspaceFileKind) hasWebViewPreview() bool {
	return kind.isDirectWebViewFile() || kind == workspaceFileSVG || kind == workspaceFileHTML || kind.isOfficeDocument()
}

func (kind workspaceFileKind) hasMarkupToggle() bool {
	return kind == workspaceFileMarkdown || kind == workspaceFileHTML
}

func (a *desktop) setExplorerOpen(open bool) {
	defer a.publishRoute()
	if a.explorer == open {
		return
	}
	a.resetFileExplorer()
	a.explorer = open
	if open {
		if t := a.current(); t != nil {
			a.retainDocumentPreviews(t.Workspace)
		}
		a.refreshFiles()
		return
	}
	a.releaseAllFilePreviews()
	// Preserve tabs and reading positions, but drop the parsed rows and
	// thumbnails for every workspace when closing the explorer.
	for _, file := range a.allWorkspaceFiles() {
		clearOfficePreview(file)
	}
	for key, load := range a.editorFileLoads {
		_, path, _ := strings.Cut(key, "\x00")
		if workspaceFileKindForPath(path).isOfficeDocument() {
			delete(a.editorFileLoads, key)
			load.cancel()
		}
	}
}

// Called only after a current load completes on the UI thread. A tool can be
// clicked before its file is created or after deletion; neither case replaces
// the existing editor with an empty or broken preview.
func (a *desktop) handleFileLoadError(root, path string, kind workspaceFileKind, err error, group int, infoGeneration uint64, intent *editorOpenIntent) {
	stale := intent != nil && intent.stale(a.editorState(root).Groups[group])
	if kind.hasMediaPlayer() && !stale {
		if media := a.mediaPlayback[workspaceKey(root)]; media != nil && media.autoplay {
			media.stopPlayback()
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		a.notifyError(locales.Text("文件不存在，可能尚未创建或已被删除：") + path)
		return
	}
	if kind.hasWebViewPreview() {
		failed := &workspaceFile{Path: path, PreviewError: err.Error(), Editor: emptyFileEditor(), loadFailed: true,
			MarkupPreview: intent.previewMarkupByDefault(kind)}
		a.editorDocuments(root)[editorDocumentKey(path)] = failed
		a.openLoadedEditorDocument(root, path, group, intent)
		a.notifyError(locales.Text("文件预览失败：") + err.Error())
		return
	}
	if note := backend.WorkspaceFilePreviewNote(err); note != "" {
		// A late fallback must not resolve a relative path in another workspace
		// or supersede a newer properties dialog, even after it was dismissed.
		if t := a.current(); stale || t == nil || !sameWorkspace(t.Workspace, root) || a.filesF.InfoGeneration != infoGeneration {
			return
		}
		a.openFileInfoWithNote(path, note)
	} else {
		a.notifyError(locales.Text("打开文件失败：") + err.Error())
	}
}

func (a *desktop) openSystemFile(path string) {
	if t := a.current(); t != nil {
		req := backend.WorkspacePathRequest{Workspace: t.Workspace, Path: path}
		a.job(func() error { return a.core.OpenWorkspaceFile(req) })
	}
}
