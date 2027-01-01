package desktop

import (
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func TestUserMessageDeleteWorksAfterBusyEnds(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "delete-after-busy", Busy: true}
	conv.Messages = []map[string]any{{"role": "user", "content": "帮我改一下这里"}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.userMessage(conv, 0, conv.Messages[0])
		})
	}, 600, 300)
	t.Cleanup(tt.Close)

	if err := tt.Hover("用户消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	conv.Busy = false
	conv.publishActivity()
	tt.Frame()
	if err := tt.Click("删除该提问及之后"); err != nil {
		t.Fatal(err)
	}
	if a.deletePrompt == nil || a.deletePrompt.MessageIndex != 0 {
		t.Fatal("删除按钮没有打开确认弹窗")
	}
}

func TestDismissingDeletePromptReleasesConversation(t *testing.T) {
	conv := searchTranscript(searchMessage("user", "test"))
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "chat", tabs: []*conversation{conv}}
	tt := ui.NewTester(a.view, 900, 560)
	t.Cleanup(tt.Close)
	tt.Frame()
	for _, escape := range []bool{false, true} {
		a.requestDeleteUserMessage(conv, 0)
		tt.Frame()
		if !tt.HasText(locales.Text("删除该提问及之后？")) {
			t.Fatal("confirmation did not open")
		}
		if escape {
			tt.Key(0, ui.KeyEscape)
		} else if err := tt.Click(locales.Text("取消")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if a.deletePrompt != nil {
			t.Fatalf("dismissed confirmation still owns a conversation (escape=%v)", escape)
		}
	}
}

func TestDeletingTailDropsOnlyObsoletePromptState(t *testing.T) {
	conv := searchTranscript(searchMessage("user", "saved"), searchMessage("user", "discarded"))
	st := conv.uiState()
	st.PromptOpen[0], st.PromptOpen[1] = true, true
	conv.MD = map[int]*markdown.Options{1: {}}
	conv.Messages = conv.Messages[:1]
	resetTranscriptAfterDelete(conv, 1)
	if !st.PromptOpen[0] || st.PromptOpen[1] || conv.MD[1] != nil {
		t.Fatal("new prompts would inherit deleted rows' expansion or markdown state")
	}
}

func TestRewrittenTranscriptRemovesStaleSearchExcerpt(t *testing.T) {
	for _, action := range []string{"delete", "compact", "automatic"} {
		t.Run(action, func(t *testing.T) {
			conv := searchTranscript(searchMessage("user", "saved"), searchMessage("user", "needle"))
			a := &desktop{page: "chat", tabs: []*conversation{conv}}
			st := conv.uiState()
			st.Search = chatSearch{Open: newViewValue(true), Query: "needle"}
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				a.chatSearchBar(conv)
			}, 900, 240)
			t.Cleanup(tt.Close)
			tt.Frame()
			if !tt.HasText("1 of 1") {
				t.Fatal("initial search did not match")
			}
			switch action {
			case "delete":
				a.finishChatHistoryDeletion(conv, 1, nil)
			case "compact":
				a.applyCompactionResult(conv, map[string]any{"summary": "summary"})
			case "automatic":
				st.AutoCompactInputs = []map[string]any{searchMessage("user", "needle needle")}
				a.applyAutoCompactionResult(conv, map[string]any{"summary": "summary"})
			}
			tt.Frame()
			if action == "automatic" {
				if !tt.HasText("1 of 2") {
					t.Fatal("search missed the inputs retained after automatic compaction")
				}
			} else if !tt.HasText(locales.Text("无结果")) || len(st.Search.cache) != 0 {
				t.Fatal("search still advertises a deleted message")
			}
		})
	}
}

func TestDeletePromptLocatesRepeatedQuestionsAfterSummary(t *testing.T) {
	for _, summarized := range []bool{false, true} {
		a := &desktop{}
		conv := searchTranscript(searchMessage("assistant", "answer"))
		if summarized {
			replaceTranscript(conv, "summary")
		}
		conv.Messages = append(conv.Messages, searchMessage("user", "repeat"), searchMessage("assistant", "answer"), searchMessage("user", "repeat"))
		for ordinal, index := range []int{1, 3} {
			a.requestDeleteUserMessage(conv, index)
			request := a.deletePrompt.Request
			want := 0
			if summarized {
				want = 2 - ordinal
			}
			if request.UserMessageIndex != ordinal || request.UserTurnsFromEnd != want {
				t.Fatalf("summary=%v: wrong occurrence for user turn %d: %+v", summarized, ordinal, request)
			}
		}
		conv.Messages = append(conv.Messages, searchMessage("user", "repeat"))
		a.confirmDeleteUserMessage(a.deletePrompt)
		if conv.deletingHistory || len(a.persistTails) != 0 {
			t.Fatal("started a destructive write with a stale prompt position")
		}
	}
}
