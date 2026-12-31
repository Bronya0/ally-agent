package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func webFetchTestConfig() ConfigState {
	return ConfigState{AllowPrivateNetwork: boolPtr(true)}
}

// readable 模式：结构化文章页应提取出干净正文，且不含导航噪声。
func TestWebFetchReadableExtractsArticle(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>测试文章 | 示例站</title></head><body>
<nav><a href="/home">首页</a> <a href="/about">关于</a></nav>
<article><h1>Go 语言并发入门</h1>
<p>` + strings.Repeat("并发编程的核心是 goroutine 与 channel。", 30) + `</p>
<pre><code>go func() { ch &lt;- 1 }()</code></pre>
</article>
<footer>版权所有</footer>
</body></html>`))
	}))
	defer server.Close()

	app := newIsolatedTestApp(t)
	result, err := app.fetchToolWithConfig(context.Background(), webFetchTestConfig(), HTTPRequestToolRequest{URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := result.(WebFetchResult)
	if !ok {
		t.Fatalf("expected readable page, got %T", result)
	}
	if !strings.Contains(got.Title, "Go 语言并发入门") && !strings.Contains(got.Title, "测试文章") {
		t.Fatalf("unexpected title: %q", got.Title)
	}
	if !strings.Contains(got.Text, "goroutine") || !strings.Contains(got.Text, "go func()") {
		t.Fatalf("expected article text with code block preserved, got: %.200q", got.Text)
	}
	if strings.Contains(got.Text, "版权所有") || strings.Contains(got.Text, "首页") {
		t.Fatalf("nav/footer noise should be stripped, got: %q", got.Text)
	}
}

// readable 模式：非文章页（纯导航）不会失败——v2 的 readerable 判定宽松，
// 会把整页文本当内容返回。记录该行为，防止误以为它会拒绝导航页。
func TestWebFetchReadableNonArticleFallsBackToPageText(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>导航站</title></head><body>
<a href="/a">A</a> <a href="/b">B</a> <a href="/c">C</a></body></html>`))
	}))
	defer server.Close()

	app := newIsolatedTestApp(t)
	// 非文章页（纯导航）Readability 不会报错，而是返回近似全页的文本；
	// 断言降级产物：title 正确、正文为链接锚文本、links 完整。
	result, err := app.fetchToolWithConfig(context.Background(), webFetchTestConfig(), HTTPRequestToolRequest{URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := result.(WebFetchResult)
	if !ok {
		t.Fatalf("expected readable page, got %T", result)
	}
	if got.Title != "导航站" {
		t.Fatalf("unexpected title: %q", got.Title)
	}
	if strings.TrimSpace(got.Text) != "A B C" {
		t.Fatalf("expected fallback link text as content, got %q", got.Text)
	}
	if len(got.Links) != 3 {
		t.Fatalf("expected all 3 links collected, got %+v", got.Links)
	}
}

func TestWebFetchDeduplicatesResolvedLinksBeforeLimit(t *testing.T) {
	base, err := url.Parse("https://example.org/docs/")
	if err != nil {
		t.Fatal(err)
	}
	page := `<a href="guide"><img></a>outside` +
		strings.Repeat(`<a href="https://example.org/docs/guide">Guide</a>`, maxWebFetchLinks) +
		`<a href="guide">Duplicate</a><a href="guide#intro">Intro</a>`
	_, links := collectHTMLTitleAndLinks([]byte(page), base)
	if len(links) != 2 || links[0].URL != "https://example.org/docs/guide" || links[0].Text != "Guide" ||
		links[1].URL != "https://example.org/docs/guide#intro" || links[1].Text != "Intro" {
		t.Fatalf("unexpected links: %+v", links)
	}
}
