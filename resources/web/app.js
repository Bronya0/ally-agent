// SPDX-License-Identifier: GPL-3.0-only
'use strict';

// No HTML from messages, model output, workspace names or tool arguments.
const $ = id => document.getElementById(id);
const chat = $('chat'), draft = $('draft'), sheet = $('sheet'), panel = $('panel');
const main = document.querySelector('main');
const node = (tag, cls = '', text = '') => {
  const el = document.createElement(tag);
  el.className = cls;
  el.textContent = text;
  return el;
};
const action = fn => async () => {
  try { await fn(); } catch (err) { if (err.name !== 'AbortError') notice(err.message); }
};
function button(label, fn, cls = 'item') {
  const el = node('button', cls, label);
  el.onclick = action(fn);
  return el;
}
const bind = (id, fn) => { $(id).onclick = action(fn); };
const short = value => value >= 1000 ? +(value/1000).toFixed(1) + 'K' : String(value || 0);
const basename = path => path?.split(/[/\\]/).filter(Boolean).pop() || path || '默认工作区';
const title = s => s.title && s.title !== basename(s.workspace) && s.title !== 'Session'
  ? s.title : s.firstPrompt || s.title || '新会话';
const enc = encodeURIComponent;
const sessionPath = s => '/sessions/' + enc(s.id);
const sshQuery = s => '?workspace=' + enc(s.workspace);
let toastTimer;
function notice(text) {
  const toast = $('toast');
  (sheet.open ? sheet : document.body).append(toast);
  toast.hidden = false;
  toast.textContent = text;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => toast.hidden = true, 3600);
}

// Credentials and drafts never enter URLs, persistent storage or the page source.
let token = '', current, models = [], defaultModel, workspace, online = false;
const sessions = new Map();
let connection, reconnect, cursor = '', listVersion = 0, viewVersion = 0, displayedSnapshot;
async function request(path, options = {}) {
  const headers = {Authorization:'Bearer ' + token, ...options.headers};
  const res = await fetch('/api/v1' + path, {...options, headers, credentials:'omit', redirect:'error', cache:'no-store'});
  if (res.status === 401 && !main.hidden) disconnect();
  return res;
}
async function api(path, body, method = body === undefined ? 'GET' : 'POST', {key,signal} = {}) {
  const headers = {};
  if (key) headers['Idempotency-Key'] = key;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await request(path, {method, headers, signal, body:JSON.stringify(body)});
  const result = await res.json();
  if (res.status === 409 && path.startsWith('/ssh/authorizations')) throw new Error('其他设备已更新授权，请重新打开 SSH 列表');
  if (!res.ok || !result.ok) {
    const error = new Error(res.status === 401 ? 'Token 无效，请重新输入' : result.error || res.statusText);
    error.status = res.status;
    throw error;
  }
  return result.data;
}
function disconnect() {
  token = '';
  connection?.abort();
  clearTimeout(reconnect);
  location.reload();
}
bind('logout', disconnect);
$('login').onsubmit = async event => {
  event.preventDefault();
  const submit = $('login').querySelector('button');
  submit.disabled = true;
  $('loginError').textContent = '';
  token = $('token').value.trim();
  try {
    const [catalog, defaults] = await Promise.all([api('/models'), api('/workspace')]);
    models = catalog.models;
    defaultModel = models.find(m => m.modelId === catalog.active.modelId) || models[0];
    workspace = defaults.workspace;
    await refreshList();
    $('token').value = '';
    $('login').hidden = true;
    main.hidden = false;
    let last;
    try { last = sessionStorage.getItem('ally-session'); } catch { /* Storage disabled. */ }
    select(sessions.get(last) || sessions.values().next().value);
    connect(true);
  } catch (err) {
    token = '';
    $('loginError').textContent = err.message;
  } finally { submit.disabled = false; }
};

// Only active runs retain live rows. History is paged into the DOM for the
// selected conversation, never mounted for the other sessions.
function session(id) {
  if (!sessions.has(id)) sessions.set(id, {id, draft:'', follow:true, plan:[], live:[]});
  return sessions.get(id);
}
function setRun(s, id) {
  if (s.runId === id) return;
  if (s.runId && !id && current !== s) s.unread = true;
  s.runId = id;
  s.waitingForAnswer = false;
  s.live = [];
  s.liveStarted = false;
  s.attempt = 0;
  s.status = id ? '正在工作…' : '';
  s.runningModel = s.runningEffort = null;
  if (s === current && id) $('live').replaceChildren();
}
async function refreshList(reload = false, signal) {
  const version = ++listVersion;
  const list = await api('/sessions?indexOnly=true',undefined,'GET',{signal});
  if (version !== listVersion) return;
  const indexed = new Set(list.sessions.map(entry => entry.id));
  for (const [id,s] of sessions) {
    if (!indexed.has(id) && s !== current && !s.draft && !s.runId && !s.sending) sessions.delete(id);
  }
  for (const entry of list.sessions) {
    const s = session(entry.id);
    const finished = s.runId && !entry.runId;
    setRun(s, entry.runId);
    if (finished && s === current) reload = true;
    const used = s.contextTokens;
    Object.assign(s, entry);
    if (current === s && used != null) s.contextTokens = used;
  }
  if (reload && current) action(() => load(current))();
  if (!main.hidden) renderControls();
}
function modelFor(s) {
  return models.find(m => m.modelId === (s?.runningModel || s?.modelId)) || defaultModel;
}
function resizeDraft() {
  draft.style.height = 'auto';
  draft.style.height = draft.scrollHeight + 'px';
}
draft.oninput = () => {
  if (current) {
    current.draft = draft.value;
    current.retry = null;
  }
  resizeDraft();
  renderSend(current,modelFor(current));
};
function follow() {
  if (current?.follow) chat.scrollTop = chat.scrollHeight;
}
chat.onscroll = () => {
  if (!current) return;
  current.follow = chat.scrollHeight - chat.scrollTop - chat.clientHeight < 55;
  current.scroll = chat.scrollTop;
  $('bottom').hidden = current.follow;
};
bind('bottom', () => { current.follow = true; follow(); });
new ResizeObserver(follow).observe(chat);
// Some mobile browsers resize only the visual viewport above the keyboard.
function fitKeyboard() {
  const v = window.visualViewport;
  if (!v || v.scale !== 1) return;
  document.body.style.height = v.height + 'px';
  document.body.style.marginTop = v.offsetTop + 'px';
}
window.visualViewport?.addEventListener('resize',fitKeyboard);
window.visualViewport?.addEventListener('scroll',fitKeyboard);
fitKeyboard();
function renderSend(s,model) {
  $('send').hidden = !!s?.runId && !draft.value.trim();
  $('send').disabled = !online || !model || !s || s.sending || s.compacting || !draft.value.trim();
  $('send').ariaLabel = s?.retry ? '重试原任务' : s?.runId ? '追加发送' : '发送';
  $('retry').hidden = !s?.retry;
}
function renderStatus(s) {
  const text = s?.compacting ? '正在压缩上下文…' : s?.status || '';
  if ($('status').textContent !== text) $('status').textContent = text;
}
function renderControls() {
  const s = current, model = modelFor(s);
  const working = [...sessions.values()].filter(x => x.runId);
  $('active').hidden = !working.length;
  $('active').textContent = working.length;
  $('active').classList.toggle('wait', working.some(x => x.waitingForAnswer));
  $('title').textContent = s ? title(s) : 'Ally';
  $('workspace').textContent = basename(s?.workspace || workspace);
  $('model').textContent = model?.displayName || model?.model || '未配置模型';
  $('effort').textContent = s?.runningEffort || s?.effort || model?.reasoningEffort || 'auto';
  $('model').disabled = $('effort').disabled = !!(s?.runId || s?.sending || !s);
  $('stop').hidden = !s?.runId;
  $('stop').disabled = !online || !!s?.stopping;
  renderSend(s,model);
  $('ask').hidden = !s?.waitingForAnswer;
  $('plan').hidden = !s?.plan.length;
  if (s?.plan.length) {
    const step = s.plan.find(p => p.status === 'in_progress');
    $('plan').replaceChildren(node('span','clip',step?.title || '任务计划'),
      node('span','',s.plan.filter(p => p.status === 'done').length + '/' + s.plan.length));
  }
  const used = s?.contextTokens || 0;
  const percent = model?.contextWindow ? Math.round(100*used/model.contextWindow) + '% · ' : '';
  $('context').textContent = '上下文 ' + percent + short(used);
  $('context').disabled = !s;
  $('ssh').textContent = 'SSH ' + (s?.ssh ?? '–');
  $('ssh').disabled = !s?.workspace;
  renderStatus(s);
  if (sheet.open && listMode && !listTimer) listTimer = setTimeout(() => {
    listTimer = null;
    if (sheet.open && listMode) drawList();
  }, 350);
}
function select(s) {
  sheet.close();
  if (current) current.scroll = chat.scrollTop;
  current = s;
  displayedSnapshot = null;
  if (s) {
    s.unread = false;
    try { sessionStorage.setItem('ally-session',s.id); } catch { /* Storage disabled. */ }
  }
  draft.value = s?.draft || '';
  draft.disabled = !s;
  resizeDraft();
  $('bottom').hidden = true;
  $('history').replaceChildren();
  $('live').replaceChildren();
  renderControls();
  if (s) { renderLive(s); action(() => load(s))(); }
  else welcome();
}
function welcome() {
  const box = node('div','welcome'), img = node('img');
  img.src = '/icon.png';
  img.width = img.height = 52;
  box.append(img,node('h2','','今天想做点什么？'),button('＋ 新建会话',createSession,'primary'));
  $('history').replaceChildren(box);
}
async function load(s) {
  const version = ++viewVersion;
  const path = sessionPath(s);
  const stillHere = () => version === viewVersion && current === s;
  // Auxiliary requests must never delay or hide the transcript.
  const oldPlan = s.plan;
  const auxiliary = async (url, apply) => {
    try {
      const data = await api(url);
      if (stillHere()) { apply(data); renderControls(); }
    } catch (err) { if (stillHere()) notice(err.message); }
  };
  auxiliary(path+'/todos', data => { if (s.plan === oldPlan) s.plan = data.todos || []; });
  if (s.workspace) action(() => refreshSSH(s))();
  action(() => contextMeter(s))();
  const snapshot = await api(path+'/messages');
  if (!stillHere()) return;
  const top = s.scroll || 0;
  displayedSnapshot = snapshot;
  renderSavedHistory(s);
  renderLive(s);
  chat.scrollTop = s.follow ? chat.scrollHeight : top;
}

// A replay beginning at run:start owns the active turn. A history request may
// already include its checkpoint; render that portion only once.
function renderSavedHistory(s) {
  const snapshot = displayedSnapshot;
  if (!snapshot || current !== s) return;
  const liveOwnsTurn = s.liveStarted && s.runId && snapshot.liveRunId === s.runId;
  historyRows(s, liveOwnsTurn ? snapshot.messages.slice(0,snapshot.liveFrom) : snapshot.messages);
}

// Basic Markdown is built with text nodes. Code, links and HTML are inert.
function codeBlock(text) {
  const box = node('div');
  box.append(button('复制', async () => {
    await navigator.clipboard.writeText(text);
    notice('已复制');
  },'copy'), node('pre','',text));
  return box;
}
function markdown(text) {
  const el = node('div','assistant');
  for (const [i,block] of text.split('```').entries()) {
    if (i%2) { el.append(codeBlock(block.replace(/^[\w.+-]*\n/,''))); continue; }
    for (const part of block.split(/(^#{1,4} [^\n]+|\*\*[^*\n]+\*\*|`[^`\n]+`)/m)) {
      if (/^#{1,4} /.test(part)) el.append(node('h2','',part.replace(/^#+ /,'')));
      else if (part.startsWith('**') && part.endsWith('**')) el.append(node('strong','',part.slice(2,-2)));
      else if (part.startsWith('`') && part.endsWith('`')) el.append(node('code','',part.slice(1,-1)));
      else el.append(part);
    }
  }
  return el;
}
function parse(value) {
  if (typeof value !== 'string') return value;
  try { return JSON.parse(value); } catch { return value; }
}
const pretty = value => typeof value === 'string' ? value : JSON.stringify(value,null,2);
function toolInfo(m) {
  const args = parse(m.args) || {}, result = parse(m.result) || {};
  const field = m.purposeField || (!m.mcpServer && !m.name?.startsWith('mcp') ? 'purpose' : '');
  const purpose = m.purpose || (field && args[field]) || (m.name === 'run_code' && args.description) || '';
  return {args,result,purpose};
}
const elapsed = ms => ms < 1000 ? ms+'ms' : (ms/1000).toFixed(1)+'s';
function toolCard(m) {
  const {args,result,purpose} = toolInfo(m);
  const failed = m.error || result.error || result.ok === false || m.status === 'error' || m.status === 'cancelled';
  const el = node('details','tool'), head = node('summary',m.pending?'running':'');
  const info = node('div','grow');
  const name = node('div','clip');
  name.append(node('b','',m.mcpTool || m.name || '工具'));
  if (args.alias || m.mcpServer) name.append(node('span','alias',' · '+(args.alias || m.mcpServer)));
  if (result.exitCode != null) name.append('  exit '+result.exitCode);
  info.append(name);
  if (purpose) info.append(node('div','purpose',purpose));
  if (failed) info.append(node('div','error clip',m.error || result.error || (m.status === 'cancelled' ? '已取消' : '执行失败')));
  const timing = node('span','',m.durationMs == null ? '' : elapsed(m.durationMs));
  if (m.pending && m.startedAtMs) timing.dataset.start = m.startedAtMs;
  head.append(node('span',failed?'mark error':'mark',m.pending?'':failed?'×':'✓'),info,timing);
  el.append(head);
  el.ontoggle = () => {
    if (!el.open || el.children.length > 1) return;
    if (m.args) el.append('参数',codeBlock(pretty(args)));
    if (m.result || m.error || m.truncated) el.append('结果',codeBlock(pretty(m.error || (m.truncated ? '事件过长，任务结束后查看历史结果' : result))));
  };
  return el;
}
setInterval(() => {
  for (const el of document.querySelectorAll('[data-start]')) el.textContent = elapsed(Math.max(0,Date.now()-Number(el.dataset.start)));
},1000);
function row(m) {
  if (m.role === 'tool_call') return toolCard(m);
  if (m.role === 'thinking') {
    const el = node('details');
    el.append(node('summary','','思考摘要'),node('div','',m.content));
    return el;
  }
  if (m.role === 'assistant' && !m.writing) return markdown(m.content);
  return node('div',m.role,m.content);
}
function historyRows(s, messages) {
  const rows = [], calls = new Map();
  for (const m of messages) {
    if (m.role === 'tool') {
      const call = calls.get(m.toolCallId);
      if (call) Object.assign(call, {result:m.content,purpose:m.purpose,status:m.status,durationMs:m.durationMs});
    } else if (m.role === 'tool_call') rows.push(m);
    else if (m.role === 'user' || m.role === 'assistant') {
      if (m.content) rows.push(m);
      for (const call of m.toolCalls || []) {
        const tool = {role:'tool_call',name:call.name,args:call.arguments};
        calls.set(call.id,tool);
        rows.push(tool);
      }
    }
  }
  const history = $('history');
  history.replaceChildren();
  let end = rows.length;
  // A phone returning from the background reloads its snapshot. Keep the
  // same first row so the saved scroll offset still refers to the same text.
  function earlier(start = Math.max(0,end-80)) {
    s.historyStart = start;
    history.prepend(...rows.slice(start,end).map(row));
    end = start;
    if (end) {
      const more = button('查看更早消息',() => {
        const height = chat.scrollHeight;
        more.remove();
        earlier();
        chat.scrollTop += chat.scrollHeight-height;
      },'copy');
      history.prepend(more);
    }
  }
  const latest = Math.max(0,end-80);
  earlier(s.follow ? latest : Math.min(s.historyStart ?? latest,latest));
}

// One authenticated SSE stream serves all sessions. Only the changed live
// rows are patched each frame. Never replay a POST on reconnect.
function renderLive(s) {
  const box = $('live');
  for (const [index,m] of s.live.entries()) {
    const old = box.children[index];
    if (old?.message === m && !m.dirty) continue;
    if (old?.message === m && m.writing) {
      const text = old.firstChild;
      text.appendData(m.content.slice(text.length));
    } else {
      const el = row(m);
      el.message = m;
      if (old?.open && old.message === m) el.open = true;
      if (old) old.replaceWith(el);
      else box.append(el);
    }
    m.dirty = false;
  }
  while (box.children.length > s.live.length) box.lastChild.remove();
}
// A frame may contain both a text delta and a run state change.
let frame, controlsDirty = false;
function schedule(updateControls) {
  controlsDirty ||= updateControls;
  if (frame) return;
  frame = requestAnimationFrame(() => {
    frame = null;
    if (current?.runId) renderLive(current);
    if (controlsDirty) renderControls();
    else renderStatus(current);
    controlsDirty = false;
    follow();
  });
}
function finishText(m) {
  if (m?.writing) { m.writing = false; m.dirty = true; }
}
function toolEvent(s,name,p) {
  const key = p.toolBatchId && p.toolCallIndex != null ? p.toolBatchId+':'+p.toolCallIndex : p.toolCallId;
  let m = s.live.findLast(x => x.role === 'tool_call' &&
    (x.key === key || x.pending && p.toolCallId && x.toolCallId === p.toolCallId));
  if (!m) {
    finishText(s.live.at(-1));
    m = {role:'tool_call',key,pending:true};
    s.live.push(m);
  }
  if (p.truncated && (name === 'tool:start' || name === 'tool:update')) delete m.args;
  if (name === 'tool:result' || name === 'tool:error') m.truncated = !!p.truncated;
  Object.assign(m,p,{dirty:true});
  if (name === 'tool:result' || name === 'tool:error') m.pending = false;
  s.status = m.pending ? toolInfo(m).purpose || m.name || '正在执行…' : '正在工作…';
}
function consume({name,payload:p}, replay) {
  if (name === 'ssh:clusters-changed') {
    if (!replay && current?.workspace) action(() => refreshSSH(current))();
    return;
  }
  if (!p?.sessionId) return;
  if (replay && (!p.runId || p.runId !== sessions.get(p.sessionId)?.runId)) return;
  const s = session(p.sessionId);
  if (name === 'run:start') {
    ++listVersion;
    setRun(s,p.runId);
    s.liveStarted = true;
    if (s === current && displayedSnapshot?.liveRunId === s.runId) renderSavedHistory(s);
    s.workspace = p.workspace || s.workspace;
    s.runningModel = p.modelId;
    s.runningEffort = p.reasoningEffort;
    s.firstPrompt ||= p.input;
    if (!s.title) s.title = s.firstPrompt;
    s.updatedAt = Date.now();
    if (p.input) s.live.push({role:'user',content:p.input});
  } else if (p.runId && s.runId !== p.runId) return;
  else if (name === 'run:done' || name === 'run:error') {
    ++listVersion;
    if (s === current) ++viewVersion;
    setRun(s,'');
    s.status = p.error || (p.status === 'cancelled' ? '已终止' : '');
    if (s === current) action(() => load(s))();
    action(refreshList)();
  } else if (name === 'plan:update') s.plan = p.plan || [];
  else if (name === 'run:compacted' && !replay && current === s) action(() => load(s))();
  else if (name === 'ask:ready' || name === 'ask:closed') {
    s.waitingForAnswer = name === 'ask:ready';
    if (!s.waitingForAnswer && sheet.open && sheet.dataset.ask === p.askId) sheet.close();
  } else if (name.startsWith('tool:')) toolEvent(s,name,p);
  else if (name === 'run:attempt') {
    finishText(s.live.at(-1));
    s.attempt = s.live.length;
    s.status = '正在工作…';
    if (!replay && current === s) action(() => contextMeter(s))();
  } else if (name === 'run:retry') {
    if (p.discardCurrentResponse) s.live = s.live.filter((m,i) => i < s.attempt || m.role === 'user');
    s.status = '正在重试…';
  } else if (name === 'run:waiting_children') {
    finishText(s.live.at(-1));
    s.status = p.parentInterrupted ? '主代理已停止，正在等待子代理' : '正在等待子代理…';
  } else if (name === 'run:inject') {
    s.status = '已收到追加消息，继续执行…';
  } else if (name === 'run:queued') {
    finishText(s.live.at(-1));
    s.live.push({role:'user',content:p.input});
  } else if (name === 'run:stream') {
    let last = s.live.at(-1);
    if (p.content) {
      if (!last?.writing) {
        last = {role:'assistant',content:'',writing:true};
        s.live.push(last);
      }
      last.content += p.content;
      last.dirty = true;
      s.status = '正在回复…';
    } else if (p.reasoningLen) {
      s.status = '正在思考…';
      if (p.reasoningPreview) {
        if (last?.role !== 'thinking') { last = {role:'thinking'}; s.live.push(last); }
        last.content = p.reasoningPreview;
        last.dirty = true;
      }
    }
  }
  if (s.live.length > 240) { s.live.splice(0,40); s.attempt = Math.max(0,s.attempt-40); }
  const delta = name === 'run:stream' || name === 'tool:update';
  if (!delta || s === current) schedule(!delta);
}
async function connect(initial = false) {
  clearTimeout(reconnect);
  connection?.abort();
  const controller = connection = new AbortController();
  // Wi-Fi changes can leave a fetch pending without an error. The server
  // sends a heartbeat every 15s. Only reconnect the read stream, never a POST.
  let lastData = Date.now();
  const watchdog = setInterval(() => {
    if (Date.now()-lastData >= 45000) controller.abort();
  },15000);
  const headers = cursor ? {'Last-Event-ID':cursor} : {};
  try {
    const res = await request('/events',{headers,signal:controller.signal});
    if (controller !== connection) return;
    if (!res.ok) throw new Error('无法接收事件');
    const firstLive = Number(res.headers.get('X-Ally-Live-From'));
    await refreshList(!initial,controller.signal);
    if (controller !== connection) return;
    online = true;
    $('offline').hidden = true;
    renderControls();
    const reader = res.body.getReader(), decoder = new TextDecoder();
    let buffer = '';
    while (controller === connection) {
      const {value,done} = await reader.read();
      if (controller !== connection || done) break;
      lastData = Date.now();
      buffer += decoder.decode(value,{stream:true});
      let next;
      while ((next = buffer.indexOf('\n\n')) >= 0) {
        const line = buffer.slice(0,next).split('\n').find(l => l.startsWith('data:'));
        buffer = buffer.slice(next+2);
        if (!line) continue;
        const event = JSON.parse(line.slice(5));
        if (event.resyncRequired) {
          cursor = '';
          for (const s of sessions.values()) {s.live = [];s.liveStarted = false;s.attempt = 0;}
          await refreshList(true,controller.signal);
          if (controller !== connection) return;
          continue;
        }
        consume(event,event.seq < firstLive);
        cursor = event.instance+':'+event.seq;
      }
    }
  } catch (err) {
    if (err.name === 'AbortError') return;
  } finally {
    clearInterval(watchdog);
    controller.abort();
    if (controller === connection && token) {
      online = false;
      $('offline').hidden = false;
      renderControls();
      reconnect = setTimeout(connect,2500);
    }
  }
}
window.addEventListener('online',() => { if (!main.hidden) connect(); });
document.addEventListener('visibilitychange',() => {
  if (!document.hidden && !main.hidden) connect();
});
bind('send',async () => {
  const s = current, text = draft.value;
  // The server may have accepted a task even if the phone lost its response.
  // An explicit retry must reuse the original request, even during a live run.
  const retry = s.retry, run = retry ? '' : s.runId;
  if (!text.trim() || s.sending || !online) return;
  s.sending = true;
  s.follow = true;
  renderControls();
  const body = retry?.body || {message:text.trim()};
  if (!run && !retry) {
    body.modelId = modelFor(s).modelId;
    if (s.effort) body.reasoningEffort = s.effort;
  }
  const key = run ? null : retry?.key || crypto.getRandomValues(new Uint32Array(4)).join('-');
  try {
    const reply = await api(sessionPath(s)+'/messages'+(run?'?runId='+enc(run):''),body,'POST',{key});
    if (s.draft === text) {
      s.retry = null;
      s.draft = '';
      if (s === current) { draft.value = ''; resizeDraft(); }
    }
    if (reply.queued) notice('已追加到当前任务');
  } catch (err) {
    action(refreshList)();
    if (err.status) throw err;
    if (key && s.draft === text) s.retry = {body,key};
    notice(run ? '追加结果未知，请先核对会话，避免重复发送' : '发送结果未知，请核对会话');
  } finally { s.sending = false; renderControls(); }
});
bind('stop',async () => {
  const s = current, run = s.runId;
  if (!run || s.stopping) return;
  s.stopping = true;
  renderControls();
  try {
    await api(sessionPath(s)+'/cancel?runId='+enc(run),{});
    if (s.runId === run) s.status = '正在终止…';
  } finally { s.stopping = false; renderControls(); }
});

// Bottom sheets share one focus boundary. Late responses can only update the
// sheet that requested them, even when switching between sessions.
let sheetVersion = 0, listMode = '', listBox, search, listTimer;
function openSheet(label,drawer = false) {
  const version = ++sheetVersion;
  listMode = '';
  sheet.dataset.ask = '';
  $('heading').textContent = label;
  sheet.classList.toggle('drawer',drawer);
  panel.replaceChildren();
  if (!sheet.open) sheet.showModal();
  sheet.scrollTop = 0;
  return () => sheet.open && version === sheetVersion;
}
bind('close',() => sheet.close());
sheet.onclose = () => { if (!sheet.open) listMode = ''; };
sheet.onclick = e => {
  const b = sheet.getBoundingClientRect();
  if (e.target === sheet && (e.clientX < b.left || e.clientX > b.right || e.clientY < b.top || e.clientY > b.bottom)) sheet.close();
};
function input(placeholder,value = '') {
  const el = node('input');
  el.placeholder = el.ariaLabel = placeholder;
  el.value = value;
  return el;
}
function list(active) {
  openSheet(active ? '正在工作' : '会话',!active);
  listMode = active ? 'active' : 'all';
  search = input('搜索会话或工作区');
  search.oninput = drawList;
  listBox = node('div','sessions');
  if (!active) panel.append(search);
  panel.append(button('＋ 新建会话',createSession,'primary'),listBox);
  drawList();
  action(refreshList)();
}
function drawList() {
  const q = search.value.trim().toLowerCase();
  const visible = [...sessions.values()].filter(s => (!q || [s.title,s.workspace,s.firstPrompt].join(' ').toLowerCase().includes(q)))
    .sort((a,b) => b.updatedAt-a.updatedAt);
  const items = [];
  for (const [label,match] of [['等待回答',s => s.waitingForAnswer],['运行中',s => s.runId && !s.waitingForAnswer],['最近会话',s => !s.runId]]) {
    if (label === '最近会话' && listMode === 'active') continue;
    const group = visible.filter(match);
    if (!group.length) continue;
    items.push(node('div','note',label));
    for (const s of group.slice(0,100)) {
      const el = button('',() => select(s),'item row'+(s === current?' selected':''));
      const info = node('div','grow');
      info.append(node('div','clip',title(s)),node('small','',basename(s.workspace)+(s.runId && s.status ? ' · '+s.status : '')));
      el.append(info);
      if (s.unread || s.runId) el.append(node('span','dot alias'));
      items.push(el);
    }
    if (group.length > 100) items.push(node('div','note','更多会话请通过搜索查看'));
  }
  listBox.replaceChildren(...items);
}
bind('menu',() => list(false));
bind('active',() => list(true));
function createSession() {
  const here = openSheet('新建会话');
  const path = input('电脑上的工作区绝对路径',current?.workspace || workspace || '');
  const label = input('会话名称（可选）');
  const create = button('新建会话',async () => {
    create.disabled = true;
    try {
      const dir = path.value.trim();
      if (dir && !/^(?:\/|[a-z]:[\\/]|\\\\)/i.test(dir)) throw new Error('请填写电脑上的绝对路径');
      const entry = await api('/sessions',{title:label.value.trim(),workspace:dir});
      ++listVersion;
      const s = Object.assign(session(entry.id),{updatedAt:entry.createdAt},entry);
      if (here()) { select(s); draft.focus(); }
    } finally { create.disabled = false; }
  },'primary');
  panel.append(label,path,create);
  const recent = [...new Set([workspace,...[...sessions.values()].map(s => s.workspace)].filter(Boolean))];
  if (recent.length) panel.append(node('div','note','最近的工作区'));
  for (const dir of recent.slice(0,12)) panel.append(button(dir,() => { path.value = dir; },'item clip'));
}
bind('new',createSession);
bind('model',() => {
  const s = current;
  openSheet('模型');
  for (const m of models) {
    const el = button('',() => {s.modelId=m.modelId;s.effort='';s.retry=null;sheet.close();renderControls();},
      'item'+(modelFor(s) === m?' selected':''));
    const info = node('div','grow',m.displayName || m.model);
    info.append(node('small','',m.providerName+' · '+m.model));
    el.append(info);
    panel.append(el);
  }
});
bind('effort',() => {
  const s = current;
  openSheet('思考等级');
  for (const level of ['auto','off','low','medium','high','xhigh','max']) {
    panel.append(button(level,() => {s.effort=level;s.retry=null;sheet.close();renderControls();},
      'item'+($('effort').textContent === level?' selected':'')));
  }
});
bind('plan',() => {
  openSheet('任务计划');
  for (const step of current.plan) {
    const mark = {done:'✓',in_progress:'◉',pending:'○'}[step.status] || '·';
    panel.append(node('div','item '+step.status,mark+'  '+step.title));
  }
});
async function contextMeter(s) {
  const run = s.runId, version = s.contextVersion = (s.contextVersion || 0) + 1;
  const ctx = await api(sessionPath(s)+'/context');
  if (current === s && run === s.runId && version === s.contextVersion) {
    s.contextTokens = ctx.total;
    renderControls();
  }
}
bind('context',async () => {
  const s = current, here = openSheet('上下文');
  const {context:c,sessionUsage:u} = await api(sessionPath(s)+'/usage');
  if (!here()) return;
  const window = modelFor(s)?.contextWindow;
  panel.append(node('strong','note',short(c.total)+(window?' / '+short(window):'')+' tokens'));
  for (const [label,n] of [['预加载上下文',c.systemPrompt],['工具定义',c.toolSchemas],['MCP 工具池',c.mcpCatalog],
    ['用户提问',c.userMessages],['AI 回复',c.assistantMsgs],['工具结果',c.toolResults],['思考',c.reasoning]]) {
    if (!n) continue;
    const line = node('div','row note');
    line.append(node('span','grow',label),short(n));
    panel.append(line);
  }
  panel.append(node('div','note','累计输入 '+short(u.inputTokens)+' · 输出 '+short(u.outputTokens)));
  for (const [label,path] of [['压缩上下文','/compact'],['快速压缩','/compact/fast']]) {
    const el = button(label,async () => {
      if (s.runId || s.compacting || !confirm(label+'将改写当前会话历史，继续吗？')) return;
      sheet.close();
      s.compacting = true;
      renderControls();
      try { await api(sessionPath(s)+path,{}); }
      finally {s.compacting=false;renderControls();if (current === s) await load(s);}
    });
    el.disabled = !!(s.runId || s.compacting);
    panel.append(el);
  }
});
function option(text, detail, checked) {
  const el = node('label','item'), box = node('input'), info = node('div','grow',text);
  box.type = 'checkbox';
  box.checked = checked;
  if (detail) info.append(node('div','note',detail));
  el.append(box,info);
  panel.append(el);
  return box;
}
let sshVersion = 0;
async function refreshSSH(s) {
  const version = ++sshVersion;
  const data = await api('/ssh/authorizations'+sshQuery(s));
  if (version === sshVersion && current === s) {
    s.ssh = data.allowed.length;
    renderControls();
  }
}
bind('ssh',async () => {
  const s = current, here = openSheet('SSH 工作区授权');
  const query = sshQuery(s);
  const {servers,allowed} = await api('/ssh/servers'+query);
  if (!here()) return;
  panel.append(node('div','note',s.workspace));
  if (!servers.length) {panel.append(node('div','note','请先在电脑上添加 SSH 节点'));return;}
  const boxes = servers.map(({alias,id,summary:v}) =>
    option(alias,[v.username+'@'+v.host+':'+v.port,v.description,v.riskLevel,v.status].filter(Boolean).join(' · '),allowed.includes(id)));
  const save = button('保存工作区授权',async () => {
    const ids = servers.filter((_,i) => boxes[i].checked).map(v => v.id);
    save.disabled = true;
    try {
      const data = await api('/ssh/authorizations'+query,{allowed:ids,expectedAllowed:allowed},'PUT');
      if (current?.workspace === s.workspace) {
        ++sshVersion;
        current.ssh = data.allowed.length;
      }
      if (here()) sheet.close();
      renderControls();
    } finally {save.disabled = false;}
  },'primary');
  panel.append(save);
});
bind('ask',async () => {
  const s = current, here = openSheet('回答问题');
  const {questions} = await api(sessionPath(s)+'/questions');
  if (!here()) return;
  const batch = questions.find(q => q.runId === s.runId);
  if (!batch) {sheet.close();await refreshList();return;}
  sheet.dataset.ask = batch.askId;
  const read = batch.request.questions.map(q => {
    panel.append(node('strong','',q.question));
    const options = q.options || [];
    const boxes = options.map(o => option(o.label+(o.recommended?' · 推荐':''),o.description,false));
    const text = input('其他回答或补充说明');
    panel.append(text);
    return () => ({questionId:q.id,selectedOptionIds:options.filter((_,i) => boxes[i].checked).map(o => o.id),customText:text.value});
  });
  const submit = button('提交回答',async () => {
    submit.disabled = true;
    try {
      await api(sessionPath(s)+'/answers',{askId:batch.askId,answers:read.map(fn => fn())});
      if (here()) sheet.close();
      await refreshList();
    } finally {submit.disabled=false;}
  },'primary');
  panel.append(submit);
});
