// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type fakeWorkspacePreview struct {
	loads, resets, destroys int
	body                    string
}

func (p *fakeWorkspacePreview) Native() ui.NativeWebView { return nil }
func (p *fakeWorkspacePreview) IsDestroyed() bool        { return p.destroys != 0 }
func (p *fakeWorkspacePreview) Destroy()                 { p.destroys++; p.body = "" }
func (p *fakeWorkspacePreview) Reset()                   { p.resets++; p.body = "" }
func (p *fakeWorkspacePreview) LoadHTML(body string)     { p.loads++; p.body = body }
func (p *fakeWorkspacePreview) LoadFile(path string) error {
	p.LoadHTML(path)
	return nil
}

func workspacePreviewTestKey(root, path string) string {
	return workspaceKey(root) + "\x00" + path
}

func TestWorkspaceImageSwitchKeepsCommittedFrame(t *testing.T) {
	root := t.TempDir()
	p := &fakeWorkspacePreview{body: "decoded first frame"}
	first := workspacePreviewTestKey(root, "first.png")
	life := workspacePreviewLifecycle{mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: first, surface: p, autoplay: true}}}
	t.Cleanup(life.release)
	ctx, pending := life.beginLoad(root, "second.png")
	if life.mountedFor(first) != nil || life.retainedImageFor(first) != p || p.body != "decoded first frame" || p.resets != 0 {
		t.Fatal("image switch cleared the committed frame")
	}
	_, latest := life.beginLoad(root, "third.webp")
	if ctx.Err() == nil || life.finishLoad(pending) || !life.finishLoad(latest) {
		t.Fatal("rapid selection accepted an outdated load")
	}
	third := workspacePreviewTestKey(root, "third.webp")
	if life.retainedImageFor(third) != p {
		t.Fatal("placeholder hid the committed image before replacement")
	}
	if err := life.mount(third, true, func() (workspacePreviewSurface, error) {
		t.Fatal("image switch recreated the native view")
		return nil, nil
	}, func(surface workspacePreviewSurface) error {
		if p.resets != 0 || p.body != "decoded first frame" {
			t.Fatal("mount cleared the old image before its replacement was ready")
		}
		surface.LoadHTML("decoded third frame")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if life.mountedFor(third) != p || p.resets != 0 || p.destroys != 0 {
		t.Fatal("image replacement churned the surface")
	}
}

func TestWorkspaceImageSwitchToOtherKindStopsRetainedPage(t *testing.T) {
	root := t.TempDir()
	p := &fakeWorkspacePreview{body: "first frame"}
	first := workspacePreviewTestKey(root, "first.png")
	life := workspacePreviewLifecycle{mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: first, surface: p, autoplay: true}}}
	t.Cleanup(life.release)
	life.beginLoad(root, "second.png")
	life.beginLoad(root, "video.mp3")
	if p.resets != 1 || p.body != "" || life.retainedImageFor(first) != nil {
		t.Fatal("non-image selection retained an outdated image page")
	}
}

func TestSuspendMountedExceptKeepsTargetAndRetiresOtherSurface(t *testing.T) {
	root := t.TempDir()
	imageKey := workspacePreviewTestKey(root, "frame.jpg")
	videoKey := workspacePreviewTestKey(root, "clip.mp4")
	t.Run("keep image", func(t *testing.T) {
		image := &fakeWorkspacePreview{body: "image frame"}
		video := &fakeWorkspacePreview{body: "video"}
		life := workspacePreviewLifecycle{
			mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: imageKey, surface: image}},
			videos:  map[string]*mountedWorkspacePreview{workspaceKey(root): {key: videoKey, surface: video}},
		}
		t.Cleanup(life.release)
		life.suspendMountedExcept(root, "frame.jpg")
		if life.mountedFor(imageKey) != image || image.resets != 0 || video.resets != 1 || life.mountedFor(videoKey) != nil {
			t.Fatal("selecting the mounted image did not retain it and retire the other video")
		}
	})
	t.Run("keep video", func(t *testing.T) {
		image := &fakeWorkspacePreview{body: "image frame"}
		video := &fakeWorkspacePreview{body: "video"}
		life := workspacePreviewLifecycle{
			mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: imageKey, surface: image}},
			videos:  map[string]*mountedWorkspacePreview{workspaceKey(root): {key: videoKey, surface: video}},
		}
		t.Cleanup(life.release)
		life.suspendMountedExcept(root, "clip.mp4")
		if life.mountedFor(videoKey) != video || video.resets != 0 || image.resets != 1 || life.mountedFor(imageKey) != nil {
			t.Fatal("selecting the mounted video did not retain it and retire the other image")
		}
	})
}

func TestWorkspacePreviewReusesCompatibleFileKinds(t *testing.T) {
	root := t.TempDir()
	var life workspacePreviewLifecycle
	creates := 0
	create := func() (workspacePreviewSurface, error) {
		creates++
		return &fakeWorkspacePreview{}, nil
	}
	for _, path := range []string{"one.mp3", "picture.jpg", "report.pdf", "page.html"} {
		_, pending := life.beginLoad(root, path)
		life.finishLoad(pending)
		policy := previewAutoplayAllowed(workspaceFileKindForPath(path).hasMediaPlayer())
		if err := life.mount(workspacePreviewTestKey(root, path), policy, create,
			func(p workspacePreviewSurface) error { p.LoadHTML(path); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	want := 1
	if !previewAutoplayAllowed(false) {
		want = 2 // Other platforms separate media playback from document pages.
	}
	if creates != want {
		t.Fatalf("compatible file types rebuilt WebView %d times, want %d", creates, want)
	}
	life.release()
}

func TestWorkspacePreviewReusesSwitchAndRefresh(t *testing.T) {
	root := t.TempDir()
	var life workspacePreviewLifecycle
	var created []*fakeWorkspacePreview
	create := func() (workspacePreviewSurface, error) {
		p := &fakeWorkspacePreview{}
		created = append(created, p)
		return p, nil
	}
	body := "first.mp3"
	load := func(p workspacePreviewSurface) error { p.LoadHTML(body); return nil }
	first := workspacePreviewTestKey(root, body)
	if err := life.mount(first, true, create, load); err != nil {
		t.Fatal(err)
	}
	if err := life.mount(first, true, create, load); err != nil || created[0].loads != 1 {
		t.Fatal("unchanged file reloaded the page", err)
	}
	for _, path := range []string{"second.mp3", "second.mp3"} {
		ctx, pending := life.beginLoad(root, path)
		if len(created) != 1 || created[0].destroys != 0 || created[0].body != "" || life.mountedFor(first) != nil {
			t.Fatal("switch did not retire content while retaining the native slot")
		}
		if !life.finishLoad(pending) || ctx.Err() == nil {
			t.Fatal("finished load retained its context")
		}
		body = path
		if err := life.mount(workspacePreviewTestKey(root, path), true, create, load); err != nil {
			t.Fatal(err)
		}
	}
	if len(created) != 1 || created[0].loads != 3 || created[0].resets != 2 || created[0].destroys != 0 {
		t.Fatalf("switch/refresh churned native resources: %+v", created)
	}
	life.release()
	if created[0].destroys != 1 || life.mounted != nil {
		t.Fatal("closing preview retained its native slot")
	}
}

func TestWorkspacePreviewRapidSwitchKeepsLatestLoad(t *testing.T) {
	root := t.TempDir()
	p := &fakeWorkspacePreview{}
	life := workspacePreviewLifecycle{mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: workspacePreviewTestKey(root, "first.mp3"), surface: p, autoplay: true}}}
	firstCtx, first := life.beginLoad(root, "second.mp3")
	_, second := life.beginLoad(root, "third.mp3")
	if firstCtx.Err() == nil || life.finishLoad(first) || !life.finishLoad(second) || p.resets != 1 || p.destroys != 0 {
		t.Fatal("rapid selection retained a stale load or churned the native slot")
	}
	creates := 0
	if err := life.mount(workspacePreviewTestKey(root, "third.mp3"), true,
		func() (workspacePreviewSurface, error) { creates++; return nil, nil },
		func(surface workspacePreviewSurface) error { surface.LoadHTML("third.mp3"); return nil }); err != nil {
		t.Fatal(err)
	}
	if creates != 0 || p.loads != 1 || p.body != "third.mp3" {
		t.Fatal("latest file was not loaded into the retained slot")
	}
	life.release()
}

func TestWorkspacePreviewSeparatesWorkspacesAndPlaybackPolicy(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	var life workspacePreviewLifecycle
	var created []*fakeWorkspacePreview
	create := func() (workspacePreviewSurface, error) {
		p := &fakeWorkspacePreview{}
		created = append(created, p)
		return p, nil
	}
	load := func(p workspacePreviewSurface) error { p.LoadHTML("preview"); return nil }
	for _, tc := range []struct {
		root, path string
		autoplay   bool
	}{{root, "one.mp3", true}, {other, "two.mp3", true}, {other, "page.html", false}} {
		if err := life.mount(workspacePreviewTestKey(tc.root, tc.path), tc.autoplay, create, load); err != nil {
			t.Fatal(err)
		}
	}
	if len(created) != 3 || created[0].destroys != 0 || created[1].destroys != 1 || created[2].destroys != 0 {
		t.Fatal("preview reused a different workspace or immutable playback policy")
	}
	life.releaseWorkspace(root)
	if created[0].destroys != 1 || created[2].destroys != 0 {
		t.Fatal("workspace close did not isolate its preview")
	}
	life.releaseWorkspace(other)
	if created[2].destroys != 1 || len(life.mounted) != 0 {
		t.Fatal("active workspace release retained its preview")
	}
}

func TestWorkspacePreviewLoadFailureReleasesReusedSlot(t *testing.T) {
	root := t.TempDir()
	p := &fakeWorkspacePreview{}
	life := workspacePreviewLifecycle{mounted: map[string]*mountedWorkspacePreview{workspaceKey(root): {key: workspacePreviewTestKey(root, "one.mp3"), surface: p, autoplay: true}}}
	failure := errors.New("invalid preview")
	err := life.mount(workspacePreviewTestKey(root, "two.mp3"), true,
		func() (workspacePreviewSurface, error) { t.Fatal("recreated compatible view"); return nil, nil },
		func(workspacePreviewSurface) error { return failure })
	if !errors.Is(err, failure) || p.destroys != 1 || len(life.mounted) != 0 {
		t.Fatal("failed replacement retained its native view")
	}
}

func TestReleaseVideoRemovesOnlyTheMatchingPlayer(t *testing.T) {
	root := t.TempDir()
	key := workspacePreviewTestKey(root, "clip.mp4")
	p := &fakeWorkspacePreview{}
	life := workspacePreviewLifecycle{videos: map[string]*mountedWorkspacePreview{
		workspaceKey(root): {key: key, surface: p},
	}}

	life.releaseVideo(workspacePreviewTestKey(root, "other.mp4"))
	if life.mountedFor(key) != p || p.destroys != 0 {
		t.Fatal("releasing a different video removed the mounted player")
	}
	life.releaseVideo(key)
	if life.mountedFor(key) != nil || p.destroys != 1 || len(life.videos) != 0 {
		t.Fatal("releasing the failed video did not destroy and remove its slot")
	}
}

func TestWorkspacePreviewScheduleNotifiesAfterMount(t *testing.T) {
	var life workspacePreviewLifecycle
	updates := make(chan func(), 1)
	completed := make(chan error, 1)
	key := "workspace\x00clip.mp4"
	life.schedule(func(fn func()) { updates <- fn }, key, true,
		func() bool { return true },
		func() (workspacePreviewSurface, error) { return &fakeWorkspacePreview{}, nil },
		func(workspacePreviewSurface) error { return nil },
		func(err error) { completed <- err })

	var update func()
	select {
	case update = <-updates:
	case <-time.After(time.Second):
		life.release()
		t.Fatal("preview timer did not publish its update")
	}
	update()
	if err := <-completed; err != nil {
		t.Fatalf("preview mount failed: %v", err)
	}
	if life.mountedFor(key) == nil {
		t.Fatal("successful mount was not retained for the preview view")
	}
	life.release()
}

func TestWorkspacePreviewQueuedCreationCannotReviveAfterRelease(t *testing.T) {
	for _, closePreview := range []bool{false, true} {
		var life workspacePreviewLifecycle
		updates := make(chan func(), 1)
		creates := 0
		visible := true
		life.schedule(func(fn func()) { updates <- fn }, "workspace\x00file.mp3", true,
			func() bool { return visible },
			func() (workspacePreviewSurface, error) { creates++; return &fakeWorkspacePreview{}, nil },
			func(workspacePreviewSurface) error { return nil },
			func(err error) {
				if err != nil {
					t.Fatal(err)
				}
			})
		var update func()
		select {
		case update = <-updates:
		case <-time.After(time.Second):
			life.release()
			t.Fatal("preview timer did not publish its update")
		}
		if closePreview {
			life.release()
		} else {
			visible = false
		}
		update()
		if creates != 0 || life.mounted != nil || life.scheduled != nil {
			t.Fatal("retired or invisible preview was recreated by a queued callback")
		}
	}
}

func TestHiddenWindowKeepsPreviewPagesUntilExplicitClose(t *testing.T) {
	root := t.TempDir()
	fileView := &fakeWorkspacePreview{body: "playing video"}
	chartView := &fakePreviewSurface{}
	a := &desktop{tabs: []*conversation{{Workspace: root}}}
	media := a.workspaceMedia()
	media.playing.Set(true)
	media.autoplay = true
	key := workspacePreviewTestKey(root, "one.mp3")
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: fileView, autoplay: true}}
	a.previews.entries = map[string]*previewEntry{"chart": {request: previewRequest{Key: "chart"}, surface: chartView}}
	for i := 0; i < 2; i++ {
		a.hideFilePreview() // The minimize handler uses the same operation.
		a.releaseHiddenWindowResources()
		if fileView.resets != 0 || fileView.body != "playing video" || fileView.destroys != 0 || chartView.destroys != 0 || !media.playing.Peek() || !media.autoplay || a.workspacePreview.mountedFor(key) != fileView {
			t.Fatal("hide/minimize retired a preview page or playback state")
		}
	}
	a.releaseAllHTMLPreviews()
	a.releaseAllFilePreviews()
	if fileView.destroys != 1 || chartView.destroys != 1 || len(a.workspacePreview.mounted) != 0 || len(a.previews.entries) != 0 || len(a.mediaPlayback) != 0 {
		t.Fatal("explicit cleanup retained preview resources")
	}
}

func TestNativePreviewResetRetiresCallbacksAndDocument(t *testing.T) {
	url := storePreviewDocument(strings.Repeat("preview", 1000))
	mediaOff, titleOff := 0, 0
	p := &nativePreview{documentURL: url, mediaToken: "old-page", state: previewLoadState{ready: true, err: errors.New("old")},
		offMedia: func() { mediaOff++ }, offTitle: func() { titleOff++ }, timer: time.NewTimer(time.Hour)}
	p.Reset()
	if _, ok := previewDocuments.Load(strings.TrimPrefix(url, "ally-preview://document/")); ok {
		t.Fatal("reset retained the old protocol document")
	}
	if mediaOff != 1 || titleOff != 0 || p.offMedia != nil || p.mediaToken != "" || p.documentURL != "" || p.timer != nil || p.state.ready || p.state.err != nil {
		t.Fatal("reset retained media callbacks, state or document data")
	}
	p.Destroy()
	p.Destroy()
	if mediaOff != 1 || titleOff != 1 || p.offTitle != nil {
		t.Fatal("destroy did not retire the base subscription exactly once")
	}
}

func TestPreviewRetryReusesLiveSurface(t *testing.T) {
	req := previewRequest{Key: "retry", Source: "chart"}
	p := &fakePreviewSurface{}
	pool := previewPool{entries: map[string]*previewEntry{req.Key: {request: req, surface: p, err: errors.New("timeout")}}}
	pool.retry(req)
	if p.loads != 1 || p.destroys != 0 || pool.entries[req.Key].surface != p || pool.entries[req.Key].err != nil {
		t.Fatal("retry unnecessarily recreated a live view")
	}
	pool.retry(previewRequest{Key: req.Key, Source: "retired source"})
	if p.loads != 1 {
		t.Fatal("retired retry changed a different preview request")
	}
	p.Destroy()
	pool.retry(req)
	if pool.entries[req.Key] != nil || p.destroys != 1 {
		t.Fatal("retry kept a destroyed view")
	}
}
