# 可重复的页面检查

`check.js` 写一个异步函数表达式，无需模块导出。替换为项目实际的路由、控件和断言。重复运行前确认起始页面、身份和数据，刷新不会撤销写入。

下面假设搜索只在点击后发起，初始列表至少两行，查询将表格缩减为一条已知记录。只验证界面时可省去接口等待。

```js
async page => {
  const key = 'ally-e2e-001';
  const origin = new URL(page.url()).origin;
  const rows = page.locator('tbody tr');
  await rows.nth(1).waitFor({ state: 'visible', timeout: 10000 });
  await page.getByPlaceholder('搜索用户', { exact: true }).fill(key);
  const [response] = await Promise.all([
    page.waitForResponse(r => {
      const u = new URL(r.url());
      return r.request().method() === 'GET' && u.origin === origin &&
        u.pathname === '/api/users' && u.searchParams.get('keyword') === key;
    }, { timeout: 10000 }),
    page.getByRole('button', { name: /^查\s*询$/ }).click()
  ]);
  if (!response.ok()) throw new Error(`查询失败 HTTP ${response.status()}`);
  await page.waitForFunction(value => {
    const rows = document.querySelectorAll('tbody tr');
    return rows.length === 1 && [...rows[0].cells].some(c => c.innerText.trim() === value);
  }, key, { timeout: 10000 });
  return { matched: key };
}
```

响应、弹窗和下载等事件都要先注册等待再触发。保留超时和断言错误。若添加 `page.on` 监听器，限制采集量并在 `finally` 中用 `page.off` 解绑。

## 一次性运行

确认会话名未占用并备好脚本后，在同一条 Bash `command` 里执行。超时预算要覆盖启动、导航和脚本等待。

```bash
set -e
cd .tmp/pw
playwright-cli -s=ally-smoke-01 open 'http://127.0.0.1:5173/users' --browser=msedge
trap 'playwright-cli -s=ally-smoke-01 close' EXIT
playwright-cli -s=ally-smoke-01 --raw run-code --filename=check.js
```
