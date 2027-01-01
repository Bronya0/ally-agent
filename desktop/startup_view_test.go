package desktop

import (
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
		for _, text := range tt.Texts() {
			if text == "正在启动…" {
				t.Fatal("startup splash still visible")
			}
		}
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
