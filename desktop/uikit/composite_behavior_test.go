package uikit

import (
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAttachmentChipUsesDisplayAndHostRemoval(t *testing.T) {
	for _, plain := range []bool{false, true} {
		t.Run(fmt.Sprintf("plain=%t", plain), func(t *testing.T) {
			removed := 0
			tt := ui.NewTester(func() {
				AttachmentChip(AttachmentChipOptions{
					Key: "file", Name: "original-file.txt", DisplayName: "file.txt",
					Error: "read failed", DisplayError: "failed", Plain: plain,
					RemoveKey: "remove", RemoveLabel: "Remove file", RemoveIcon: shellTestIcon,
					OnRemove: func() { removed++ },
				})
			}, 240, 100)
			t.Cleanup(tt.Close)
			if !tt.HasText("file.txt") || (!plain && !tt.HasText("failed")) {
				t.Fatal("attachment display name or error missing")
			}
			if err := tt.Click("Remove file"); err != nil {
				t.Fatal(err)
			}
			if removed != 1 {
				t.Fatalf("remove invoked %d times", removed)
			}
		})
	}
}

func TestCodePreviewScrollRevealsLongOutput(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			CodePreview(CodePreviewOptions{Key: "output", Label: "Output", Expanded: true, Height: 80}, func() {
				ui.Column().Children(func() {
					for i := range 20 {
						ui.Text(fmt.Sprintf("line-%02d", i)).Style(s.Height(20), s.NoShrink(true)).Selectable()
					}
				})
			})
			ui.Text("After preview")
		})
	}, 300, 180)
	t.Cleanup(tt.Close)
	first, ok := tt.Find("line-00")
	if !ok {
		t.Fatal("first output row missing")
	}
	after, ok := tt.Find("After preview")
	if !ok || after.Y > 100 {
		t.Fatalf("output displaced following row: %+v", after)
	}
	tt.Scroll(first.Center(), 0, 2000)
	tt.Advance(time.Second)
	last, ok := tt.Find("line-19")
	if !ok || last.Y < 0 || last.Y+last.H > after.Y+1 {
		t.Fatalf("last output not revealed inside viewport: %+v", last)
	}
	after2, ok := tt.Find("After preview")
	if !ok || after2 != after {
		t.Fatalf("following row moved during scroll: %+v", after2)
	}
}

func TestCompactNoticePreservesErrorAndNormalizesWarning(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			CompactNotice(NoticeWarn, "a warning\nwith details")
			CompactNotice(NoticeDanger, "fixture error")
		})
	}, 400, 200)
	t.Cleanup(tt.Close)
	if !tt.HasText("a warning with details") || !tt.HasText("fixture error") {
		t.Fatal("warning or error not displayed")
	}
}

func TestPlainAttachmentLongNameKeepsRemoveReachable(t *testing.T) {
	removed := 0
	name := strings.Repeat("very-long-attachment-name-", 12) + ".png"
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
			AttachmentChip(AttachmentChipOptions{Key: "file", Name: name, Plain: true,
				RemoveKey: "remove", RemoveLabel: "Remove attachment", OnRemove: func() { removed++ }})
		})
	}, 320, 240)
	t.Cleanup(tt.Close)
	item, ok := tt.AccessNamed("Remove attachment")
	if !ok || item.Offscreen || item.Bounds.X < 0 || item.Bounds.X+item.Bounds.W > 321 || item.Bounds.Y+item.Bounds.H > 241 {
		t.Fatalf("remove outside parent: %+v", item)
	}
	if err := tt.Click("Remove attachment"); err != nil || removed != 1 {
		t.Fatalf("remove unreachable: %v, count=%d", err, removed)
	}
}
