package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"bytes"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestStartupShellIsStatic(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		a := &desktop{page: "chat", prefs: defaultPrefs()}
		a.prefs.Appearance = appearance
		builds := 0
		tt := ui.NewTester(func() { builds++; a.startupView() }, 900, 620)
		before := append([]byte(nil), tt.Image().Pix...)
		count := builds
		tt.Advance(time.Second)
		if builds != count {
			t.Fatalf("startup scheduled repeated view builds: %d", builds-count)
		}
		if !bytes.Equal(before, tt.Image().Pix) {
			t.Fatal("startup shell animated while waiting")
		}
		if _, ok := tt.Find(locales.Text("正在加载…")); !ok {
			t.Fatal("startup shell is empty")
		}
		a.tabs = []*conversation{{ID: "initial-chat", Workspace: t.TempDir()}}
		a.ready = true
		a.publishRoute()
		tt.Advance(time.Millisecond)
		if _, ok := tt.Find(locales.Text("消息输入框")); !ok {
			t.Fatal("the first ready frame did not mount the usable composer")
		}
		if _, ok := tt.Find(locales.Text("正在加载…")); ok {
			t.Fatal("startup status remained over the ready composer")
		}
		tt.Close()
	}
}
func TestStartupFailureRemainsVisible(t *testing.T) {
	a := &desktop{startupError: "启动失败：测试错误"}
	tt := ui.NewTester(func() { c := ui.Current(); c.SetTheme(a.theme()); a.startupBody() }, 600, 200)
	if _, ok := tt.Find(a.startupError); !ok {
		t.Fatal("startup error was hidden")
	}
}

func TestDataUpgradeUsesSameWindowAndHidesShell(t *testing.T) {
	a := &desktop{page: "chat", prefs: defaultPrefs()}
	a.dataUpgrade.Set(dataUpgradeRunning)
	tt := ui.NewTester(a.startupView, 900, 620)
	if _, ok := tt.Find(locales.Text("数据格式升级中…")); !ok {
		t.Fatal("missing upgrade notice")
	}
	if a.route != nil {
		t.Fatal("normal shell mounted during migration")
	}
	progress := backend.MigrationProgress{Phase: backend.MigrationSessions, Done: 2, Total: 3}
	a.dataUpgradeProgress.Set(progress)
	tt.Advance(time.Millisecond)
	if _, ok := tt.Find(migrationProgressText(progress)); !ok {
		t.Fatal("migration count did not update")
	}
	progress = backend.MigrationProgress{Phase: backend.MigrationVerifying, Done: 1, Total: 2}
	a.dataUpgradeProgress.Set(progress)
	tt.Advance(time.Millisecond)
	if _, ok := tt.Find(migrationProgressText(progress)); !ok {
		t.Fatal("verification phase did not update")
	}
	a.dataUpgrade.Set("")
	tt.Advance(time.Millisecond)
	if _, ok := tt.Find(locales.Text("数据格式升级中…")); ok {
		t.Fatal("upgrade notice remained")
	}
	if a.route == nil {
		t.Fatal("normal shell not mounted after completion")
	}
}

func TestDataUpgradeErrorRemainsVisible(t *testing.T) {
	a := &desktop{page: "chat", prefs: defaultPrefs(), startupError: "upgrade fixture failed"}
	a.dataUpgrade.Set(dataUpgradeFailed)
	tt := ui.NewTester(a.startupView, 900, 620)
	if _, ok := tt.Find(a.startupError); !ok {
		t.Fatal("migration failure hidden")
	}
	if _, ok := tt.Find(locales.Text("关闭")); !ok {
		t.Fatal("cannot close failed upgrade")
	}
	if a.route != nil {
		t.Fatal("shell mounted on migration failure")
	}
}
