// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Playlist policies, shared by every media preview in this window.
const (
	mediaModeNone       = "不循环"
	mediaModeSequential = "顺序循环"
	mediaModeRandom     = "随机循环"
	mediaModeSingle     = "单一循环"
)

// mediaTitlePrefix marks page-to-host signals; it must match the prefix used
// by workspaceMediaScript.
const mediaTitlePrefix = "ally-media:"

var mediaModes = []string{mediaModeNone, mediaModeSequential, mediaModeRandom, mediaModeSingle}

// Playback options live only in this desktop instance, never in persisted prefs.
type workspaceMediaState struct {
	mode     string
	playing  viewValue[bool]
	enhance  viewValue[bool]
	autoplay bool
}

// Playback belongs to the editor tab; mode and enhancement remain window-wide.
func (a *desktop) mediaForWorkspace(workspace string) *workspaceMediaState {
	key := workspaceKey(workspace)
	if a.mediaPlayback == nil {
		a.mediaPlayback = make(map[string]*workspaceMediaState)
	}
	state := a.mediaPlayback[key]
	if state == nil {
		state = &workspaceMediaState{}
		a.mediaPlayback[key] = state
	}
	a.media.ensureMode()
	state.mode = a.media.mode
	return state
}

func (a *desktop) workspaceMedia() *workspaceMediaState {
	if tab := a.current(); tab != nil {
		return a.mediaForWorkspace(editorScopeForTab(tab).key())
	}
	a.media.ensureMode()
	return &a.media
}

func (s *workspaceMediaState) ensureMode() {
	if s.mode == "" {
		s.mode = mediaModeNone
	}
}

func (s *workspaceMediaState) stopPlayback() {
	s.autoplay = false
	s.playing.Set(false)
}

// continueAfterEnd preserves playback intent across a playlist transition.
// Single-repeat stays in the current element; no-repeat stops at the end.
func (s *workspaceMediaState) continueAfterEnd() bool {
	s.ensureMode()
	if s.mode == mediaModeNone {
		s.stopPlayback()
		return false
	}
	if !s.playing.Peek() || s.mode == mediaModeSingle {
		return false
	}
	s.autoplay = true
	return true
}

func mediaNextIndex(index, count int, mode string, delta int) int {
	if count == 0 || index < 0 {
		return -1
	}
	if mode == mediaModeRandom && count > 1 {
		return (index + 1 + rand.IntN(count-1)) % count
	}
	return (index + delta + count) % count
}

// mediaPlaylist lists the files beside file that share its kind, plus the
// index of file itself (-1 when the folder snapshot does not contain it).
func (a *desktop) mediaPlaylist(file *workspaceFile) ([]string, int) {
	parent := fileParent(file.Path)
	entries := a.files
	if parent != "" && parent != "." {
		entries = a.fileChildren[parent]
	}
	kind := workspaceFileKindForPath(file.Path)
	current := normalizeExplorerPath(file.Path)
	paths := make([]string, 0, len(entries))
	index := -1
	for _, entry := range entries {
		if entry.Dir || workspaceFileKindForPath(entry.Path) != kind {
			continue
		}
		if normalizeExplorerPath(entry.Path) == current {
			index = len(paths)
		}
		paths = append(paths, entry.Path)
	}
	return paths, index
}

// mediaNeighbours resolves where a manual step would land. An empty path means
// the step would stay on the current file, so its button stays disabled.
func (a *desktop) mediaNeighbours(file *workspaceFile) (previous, next string) {
	paths, index := a.mediaPlaylist(file)
	pick := func(delta int) string {
		target := mediaNextIndex(index, len(paths), a.media.mode, delta)
		if target < 0 || target == index {
			return ""
		}
		return paths[target]
	}
	return pick(-1), pick(1)
}

func (a *desktop) stepWorkspaceMedia(file *workspaceFile, delta int, automatic bool) bool {
	if !a.workspaceMediaPreviewVisible(file) {
		return false
	}
	media := a.mediaForWorkspace(editorScopeForTab(a.current()).key())
	if automatic && !media.continueAfterEnd() {
		return false
	}
	previous, next := a.mediaNeighbours(file)
	target := next
	if delta < 0 {
		target = previous
	}
	if target == "" {
		if automatic {
			// A one-file playlist still repeats without creating a new preview.
			media.autoplay = false
			if p := a.nativeVideoFor(file); p != nil && p.player != nil {
				p.ended = false
				p.player.Play()
			} else {
				a.mediaCommand(file, "window.allyMedia?.play(true)")
			}
			return true
		}
		return false
	}
	scope := editorScopeForTab(a.current())
	state := a.editorStates[scope.key()]
	group := a.editorGroupContaining(scope, file.Path)
	if state != nil && state.PreviewGroupSet && editorDocumentKey(state.PreviewFile) == editorDocumentKey(file.Path) {
		group = state.PreviewGroup
	}
	if group < 0 {
		return false
	}
	playing := media.playing.Peek()
	media.autoplay = automatic || playing
	if playing {
		a.pauseWorkspaceMediaTransport(scope, file)
	}
	a.openWorkspaceMediaInGroup(scope, target, group)
	return true
}

func (a *desktop) openWorkspaceMediaInGroup(scope editorScope, path string, group int) {
	state := a.editorState(scope)
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		return
	}
	if file := a.editorDocument(scope, path); file != nil {
		a.openLoadedEditorDocument(scope, file.Path, group, nil)
		return
	}
	a.loadWorkspaceFile(scope, path, nil, group, workspaceFileLoadOptions{})
}

func (a *desktop) pauseWorkspaceMediaPreview(scope editorScope, file *workspaceFile) {
	media := a.mediaForWorkspace(scope.key())
	media.stopPlayback()
	a.pauseWorkspaceMediaTransport(scope, file)
}

func (a *desktop) pauseWorkspaceMediaTransport(scope editorScope, file *workspaceFile) {
	if p := a.nativeVideoForWorkspace(scope, file); p != nil && p.player != nil {
		p.pause()
		return
	}
	a.mediaCommandForWorkspace(scope, file, "window.allyMedia?.play(false)")
}

func (a *desktop) mediaCommand(file *workspaceFile, command string) {
	if tab := a.current(); tab != nil {
		a.mediaCommandForWorkspace(editorScopeForTab(tab), file, command)
	}
}

func (a *desktop) mediaCommandForWorkspace(scope editorScope, file *workspaceFile, command string) {
	surface, ok := a.workspacePreview.mountedFor(workspaceFilePreviewKeyFor(scope, file)).(*nativePreview)
	if !ok || surface.mediaToken == "" || surface.view == nil {
		return
	}
	// The async command may reach a reused view after another file loads.
	command = fmt.Sprintf("if(window.allyMedia?.token===%q){%s}", surface.mediaToken, command)
	page := surface.view.Page()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = page.EvalContext(ctx, command)
	}()
}

func (a *desktop) workspaceMediaToolbar(file *workspaceFile, scope editorScope, group int) {
	key := fmt.Sprintf("media-toolbar-%s-%d-%s", scope.key(), group, editorDocumentKey(file.Path))
	activate := func() bool {
		if !a.workspaceFileCurrent(scope, file) {
			return false
		}
		a.selectEditorDocument(scope, file.Path, group, false)
		return true
	}
	// The directory can arrive or change after the pane is mounted. Both
	// directions wrap, so their availability is independent of the loop mode.
	noNeighbour := ui.NewMemo(func() bool {
		a.viewRevision("file-tree").Get()
		paths, index := a.mediaPlaylist(file)
		return index < 0 || len(paths) < 2
	})
	localizedSelect(&a.media.mode, mediaModes).Key(key + "-mode").Style(style.Width(108)).OnChange(func() {
		if activate() {
			a.syncMediaOptions(file)
		}
	})
	ui.DynamicOn(a.mediaForWorkspace(scope.key()).playing.Get, func(playing bool) {
		label := locales.Text("播放")
		if playing {
			label = locales.Text("暂停")
		}
		uikit.Tooltip(flat(label).Key(key+"-play").OnClick(func() {
			if activate() {
				a.toggleMediaPlayback(file)
			}
		}), locales.Text("空格：播放/暂停；← →：切换同目录同类型媒体；图片每 5 秒切换"))
	})
	flat(locales.Text("上一个")).Key(key + "-previous").Disabled(noNeighbour.Get).OnClick(func() {
		if activate() {
			a.stepWorkspaceMedia(file, -1, false)
		}
	})
	flat(locales.Text("下一个")).Key(key + "-next").Disabled(noNeighbour.Get).OnClick(func() {
		if activate() {
			a.stepWorkspaceMedia(file, 1, false)
		}
	})
	if workspaceFileKindForPath(file.Path) == workspaceFileImage {
		ui.DynamicOn(a.media.enhance.Get, func(enhance bool) {
			label := locales.Text("画质增强：关")
			if enhance {
				label = locales.Text("画质增强：开")
			}
			uikit.Tooltip(flat(label).Key(key+"-enhance").OnClick(func() {
				if activate() {
					a.media.enhance.Set(!a.media.enhance.Peek())
					a.syncMediaOptions(file)
				}
			}), locales.Text("轻微减淡与锐化，仅影响预览"))
		})
	}
}

func (a *desktop) workspaceMediaShortcuts(file *workspaceFile, scope editorScope, group int) {
	activate := func() { a.selectEditorDocument(scope, file.Path, group, false) }
	ui.
		Shortcut(0, ui.KeyLeft, func() { activate(); a.stepWorkspaceMedia(file, -1, false) })
	ui.Shortcut(0, ui.KeyRight, func() { activate(); a.stepWorkspaceMedia(file, 1, false) })
	ui.Shortcut(0, ui.KeySpace, func() { activate(); a.toggleMediaPlayback(file) })
}

func (a *desktop) toggleMediaPlayback(file *workspaceFile) {
	media := a.workspaceMedia()
	playing := !media.playing.Peek()
	media.playing.Set(playing)
	if p := a.nativeVideoFor(file); p != nil && p.player != nil {
		if playing {
			if p.ended {
				p.player.Seek(0)
				p.ended = false
			}
			p.paused = false
			p.player.Play()
			if p.timer == nil {
				a.watchWorkspaceVideo(p, file, a.workspaceFilePreviewKey(file))
			}
		} else {
			p.player.Pause()
		}
		return
	}
	a.mediaCommand(file, fmt.Sprintf("window.allyMedia?.play(%t)", playing))
}

func (a *desktop) syncMediaOptions(file *workspaceFile) {
	if p := a.nativeVideoFor(file); p != nil && p.player != nil {
		p.player.SetLoop(a.media.mode == mediaModeSingle)
		return
	}
	a.mediaCommand(file, fmt.Sprintf("window.allyMedia?.configure(%t,%t)", a.media.mode == mediaModeSingle, a.media.enhance.Peek()))
}

func workspaceMediaAction(title, token string) (string, bool) {
	if token == "" {
		return "", false
	}
	rest, ok := strings.CutPrefix(title, mediaTitlePrefix+token+":")
	if !ok {
		return "", false
	}
	action, serial, ok := strings.Cut(rest, ":")
	if !ok || serial == "" {
		return "", false
	}
	switch action {
	case "next", "previous", "ended", "play", "pause":
		return action, true
	default:
		return "", false
	}
}

func (a *desktop) attachWorkspaceMedia(surface *nativePreview, file *workspaceFile, token string) {
	if surface.offMedia != nil {
		surface.offMedia()
	}
	surface.mediaToken = token
	key := a.workspaceFilePreviewKey(file)
	surface.offMedia = surface.view.Page().OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		action, ok := workspaceMediaAction(e.Title, token)
		if !ok {
			return
		}
		a.win.Update(func() {
			a.handleWorkspaceMediaAction(surface, file, key, token, action)
		})
	})
}

func (a *desktop) handleWorkspaceMediaAction(surface *nativePreview, file *workspaceFile, key, token, action string) {
	workspace, _, _ := strings.Cut(key, "\x00")
	if surface.IsDestroyed() || surface.mediaToken != token || !a.workspaceFileCurrent(editorScopeForKey(workspace), file) || a.workspacePreview.mountedFor(key) != surface {
		return
	}
	media := a.mediaForWorkspace(workspace)
	if action == "play" || action == "pause" {
		media.playing.Set(action == "play")
		return
	}
	if !a.workspaceMediaPreviewVisible(file) {
		if action == "ended" {
			media.stopPlayback()
		}
		return
	}
	switch action {
	case "next":
		a.stepWorkspaceMedia(file, 1, false)
	case "previous":
		a.stepWorkspaceMedia(file, -1, false)
	case "ended":
		a.stepWorkspaceMedia(file, 1, true)
	}
}

// Replace only the decoded image node. No navigation, clearing or native-view
// remount is involved; the old frame remains committed during the bounded load.
func (p *nativePreview) replaceImage(options workspaceMediaOptions) {
	p.retireContent()
	p.state.begin()
	p.state.ready, p.imageDocument = true, true
	p.watchFailures("about:blank")
	generation, browser, update := p.state.generation, p.browser, p.update
	encoded, _ := json.Marshal(options)
	code := fmt.Sprintf("window.allyMedia.replaceImage(%s,%d)", encoded, generation)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	p.probeCancel = cancel
	go func() {
		value, err := browser.EvalContext(ctx, code)
		canceled := ctx.Err() == context.Canceled
		cancel()
		if canceled {
			return
		}
		update(func() {
			if p.IsDestroyed() || p.state.generation != generation || p.state.err != nil {
				return
			}
			p.probeCancel = nil
			if err != nil || value != true {
				if err == nil {
					err = fmt.Errorf("%s", locales.Text("图片替换未完成"))
				}
				p.failContent(generation, fmt.Errorf(locales.Text("图片预览加载失败：%w"), err), false)
			}
		})
	}()
}

// A fixed, dependency-free bridge. The page has no filesystem or host bindings.
const workspaceMediaScript = `<script>
(()=>{
let m=document.querySelector('video,audio,img'); const image=m.tagName==='IMG';
let token=TOKEN;
let playing=false,timer=0,serial=0,revision=0,pending=null,single=false,enhance=false;
const emit=a=>{document.title='ally-media:'+token+':'+a+':'+(++serial)};
const schedule=()=>{clearTimeout(timer);if(image&&playing&&!pending)timer=setTimeout(()=>{if(m.dataset.single)schedule();else{playing=false;emit('ended')}},5000)};
const play=on=>{if(image){playing=on;schedule();emit(on?'play':'pause')}else if(on){m.play().catch(()=>emit('pause'))}else m.pause()};
const configure=(s,e)=>{single=s;enhance=e;m.loop=s;m.dataset.single=s?'1':'';m.style.filter=e?'saturate(.94) brightness(1.025) url(#sharpen)':'';schedule()};
const replaceImage=async(o,id)=>{
 if(!image)throw new Error(ERR_NOT_IMAGE);
 if(id<=revision)return false;
 revision=id;if(pending)pending.cancel();clearTimeout(timer);
 token=o.token;window.allyMedia.token=token;playing=o.start;single=o.single;enhance=o.enhance;
 const next=new Image();next.alt='';
 const job={cancel:null};pending=job;
 try{
  const loaded=await new Promise((resolve,reject)=>{
   let done=false;const finish=(error,ready)=>{if(done)return;done=true;clearTimeout(timeout);next.onload=next.onerror=null;if(!ready)next.removeAttribute('src');if(error)reject(error);else resolve(ready)};
   const timeout=setTimeout(()=>finish(new Error(ERR_IMAGE_TIMEOUT),false),10000);
   job.cancel=()=>finish(null,false);
   next.onerror=()=>finish(new Error(ERR_IMAGE_DECODE),false);
   next.onload=async()=>{try{await next.decode();finish(null,true)}catch(error){finish(error,false)}};
   next.src=o.source;
  });
  if(!loaded||revision!==id)return false;
  configure(single,enhance);next.style.filter=m.style.filter;next.dataset.single=m.dataset.single;
  m.replaceWith(next);m=next;pending=null;play(playing);return true;
 }catch(error){if(pending===job){pending=null;playing=false;emit('pause')}throw error}
};
window.allyMedia={token,play,configure,replaceImage};
if(!image){m.addEventListener('ended',()=>emit('ended'));m.addEventListener('play',()=>emit('play'));m.addEventListener('pause',()=>{if(!m.ended)emit('pause')})}
document.addEventListener('keydown',e=>{if(e.altKey||e.ctrlKey||e.metaKey||e.repeat)return;if(e.key==='ArrowLeft'||e.key==='ArrowRight'){e.preventDefault();emit(e.key==='ArrowLeft'?'previous':'next')}else if(e.code==='Space'){e.preventDefault();play(image?!playing:m.paused)}},true);
m.addEventListener('error',()=>{clearTimeout(timer);emit('pause')});
window.allyMedia.configure(SINGLE,ENHANCE);
if(START) {if(image){if(m.complete)play(true);else m.addEventListener('load',()=>play(true),{once:true})}else play(true)}
})();</script>`
