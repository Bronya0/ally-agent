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
const workspaceName = s => s?.temporary ? '临时工作区' : basename(s?.workspace || workspace);
function title(s) {
  const text = s.title && s.title !== basename(s.workspace) && s.title !== 'Session'
    ? s.title : s.firstPrompt || (s.temporary ? '' : s.title);
  // Older index previews have already flattened the attachment manifest.
  return text?.replace(/(?:^|\s)Attached files: 1\. .*/,'').trim() || '新会话';
}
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
  if (!sessions.has(id)) sessions.set(id, {id, draft:'', photos:[], follow:true, plan:[], live:[]});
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
  if (s === current && id) { liveRows = []; $('live').replaceChildren(); }
}
async function refreshList(reload = false, signal) {
  const version = ++listVersion;
  const list = await api('/sessions?indexOnly=true',undefined,'GET',{signal});
  if (version !== listVersion) return;
  const indexed = new Set(list.sessions.map(entry => entry.id));
  for (const [id,s] of sessions) {
    if (!indexed.has(id) && s !== current && !s.draft && !s.photos.length && !s.preparing && !s.runId && !s.sending) sessions.delete(id);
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
draft.onkeydown = e => {
  if (e.key !== 'Enter' || e.shiftKey || e.isComposing || e.keyCode === 229) return;
  e.preventDefault();
  if (!e.repeat) $('send').click();
};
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
  const empty = !draft.value.trim() && !s?.photos.length;
  $('add').disabled = !s || s.preparing || s.sending;
  $('send').hidden = !!s?.runId && empty;
  $('send').disabled = !online || !model || !s || s.sending || s.compacting || s.preparing || empty;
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
  $('title').textContent = s ? title(s) : '新会话';
  $('workspace').textContent = workspaceName(s);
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
  historyPrompts = [];
  $('prompts').hidden = true;
  renderPhotos();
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
  liveRows = [];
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
function copyButton(text,label = '复制') {
  return button(label,async () => {
    await navigator.clipboard.writeText(text);
    notice('已复制');
  },'copy');
}
function codeBlock(text) {
  const box = node('div','code-block');
  box.append(copyButton(text),node('pre','',text));
  return box;
}
function markdown(text) {
  const el = node('div','assistant');
  for (const [i,raw] of text.split('```').entries()) {
    if (i%2) { el.append(codeBlock(raw.replace(/^[\w.+-]*\r?\n/,''))); continue; }
    const block = raw.replace(/^[\r\n]+|[\r\n]+$/g,'');
    for (const part of block.split(/(^#{1,4} [^\n]+|\*\*[^*\n]+\*\*|`[^`\n]+`)/m)) {
      if (/^#{1,4} /.test(part)) el.append(node('h2','',part.replace(/^#+ /,'')));
      else if (part.startsWith('**') && part.endsWith('**')) el.append(node('strong','',part.slice(2,-2)));
      else if (part.startsWith('`') && part.endsWith('`')) el.append(node('code','',part.slice(1,-1)));
      else el.append(part);
    }
  }
  const actions = node('div','message-actions');
  actions.append(copyButton(text,'复制回答'),button('快捷消息',() => quickMessages(),'copy'));
  el.append(actions);
  return el;
}
function parse(value) {
  if (typeof value !== 'string') return value;
  try { return JSON.parse(value); } catch { return value; }
}
const pretty = value => typeof value === 'string' ? value : JSON.stringify(value,null,2);
function toolInfo(m) {
  const args = parse(m.args) || {};
  const field = m.purposeField || (!m.mcpServer && !m.name?.startsWith('mcp') ? 'purpose' : '');
  const purpose = m.purpose || (field && args[field]) || (m.name === 'run_code' && args.description) || '';
  return {args,purpose};
}
function suggestions(items) {
  const box = node('div','suggestions');
  for (const text of items) {
    box.append(button(text,() => {
      if (!current || current.sending || current.preparing) return;
      const sendNow = !draft.value && !current.photos.length && !current.runId && online;
      draft.value += (draft.value ? '\n' : '') + text;
      draft.oninput();
      if (sendNow && !$('send').disabled) $('send').click();
      else draft.focus();
    },'chip'));
  }
  return box;
}
function toolCard(m, existing) {
  const {args,purpose} = toolInfo(m);
  const result = parse(m.result) ?? {};
  const failed = m.error || result.error || result.ok === false || Number(result.exitCode) > 0 || ['error','cancelled'].includes(m.status);
  if (m.name === 'suggest' && !m.pending && !failed &&
      (m.status === 'success' || result.ok || result.items || result.data?.items || typeof result === 'string' && result.startsWith('// suggest | count='))) {
    const items = result.data?.items || result.items || args.items;
    if (Array.isArray(items)) {
      const choices = items.filter(x => typeof x === 'string' && x.trim()).slice(0,4);
      if (choices.length) return suggestions(choices);
    }
  }
  // Keep the animated mark mounted while the streamed arguments change.
  const el = existing || node('details','tool');
  const head = existing?.firstChild || node('summary',m.pending?'running':'');
  const name = m.mcpTool || m.name || '工具';
  if (!existing) {
    head.append(node('span',failed?'mark error':'mark',m.pending?'':failed?'×':'✓'),
      node('b','clip'),node('span','clip grow'));
    el.append(head);
  }
  head.children[1].textContent = name;
  head.lastChild.textContent = purpose || args.alias || m.mcpServer || (failed?'执行失败':'');
  if (!failed && !m.pending) el.classList.add('completed');
  el.ontoggle = () => {
    if (!el.open || el.children.length > 1) return;
    if (purpose) el.append(node('div','note',purpose));
    if (m.args) el.append('参数',codeBlock(pretty(args)));
    if (m.error) el.append(node('div','error',m.error));
    if (m.result != null || m.truncated) el.append('结果',codeBlock(pretty(m.truncated ? '事件过长，任务结束后查看历史结果' : result)));
  };
  if (existing && el.children.length > 1) {
    while (el.lastChild !== head) el.lastChild.remove();
    el.ontoggle();
  }
  return el;
}

// Keep active and failed calls visible. Group only adjacent completed calls.
function groupedRows(elements) {
  const out = [];
  for (let i=0;i<elements.length;) {
    let end = i;
    while (end<elements.length && elements[end].classList.contains('completed')) end++;
    if (end-i < 3) { out.push(elements[i++]); continue; }
    const group = node('details','tools');
    group.open = !!elements[i].closest('.tools')?.open || elements.slice(i,end).some(e => e.open);
    group.append(node('summary','', (end-i)+' 次工具调用'));
    for (let k=i;k<end;k+=256) group.append(...elements.slice(k,Math.min(k+256,end)));
    out.push(group);
    i = end;
  }
  return out;
}
function promptRow(m) {
  const box = node('div','prompt'), bubble = node('div','user');
  const text = node('div','',m.content);
  bubble.append(text);
  if (m.hasAttachments) bubble.append(node('small','','含附件'));
  const actions = node('div','message-actions');
  if (m.content.length > 260 || m.content.split('\n',7).length > 6) {
    text.classList.add('folded');
    const toggle = button('展开提问',() => {
      toggle.textContent = text.classList.toggle('folded') ? '展开提问' : '收起提问';
    },'copy');
    actions.append(toggle);
  }
  if (m.content) actions.append(copyButton(m.content,'复制'));
  box.append(bubble,actions);
  return box;
}
function turnFooter(turn) {
  const input = turn.input === 'unknown' ? '–' : turn.input.replace(' (partial)','（部分）');
  return node('div','turn', [turn.time.slice(11,16),turn.duration,turn.steps != null && turn.steps+' 步',
    '输入 '+input,'输出 '+turn.output].filter(Boolean).join(' · '));
}
function row(m) {
  if (m.role === 'turn') return turnFooter(m.turn);
  if (m.role === 'tool_call') return toolCard(m);
  if (m.role === 'user') return promptRow(m);
  if (m.role === 'thinking') {
    const el = node('details');
    el.append(node('summary','','思考摘要'),node('div','',m.content));
    return el;
  }
  if (m.role === 'assistant' && !m.writing) return markdown(m.content);
  return node('div',m.role,m.content);
}
let historyPrompts = [];
bind('prompts',() => {
  const s = current;
  openSheet('提问导航');
  const source = historyPrompts;
  const prompts = [...source];
  for (const m of s.live) {
    if (m.role === 'user') prompts.push({text:m.content,find:() => liveRows.find(el => el.message === m)});
  }
  for (let i=prompts.length-1;i>=0;i--) {
    const {text,find} = prompts[i];
    panel.append(button((i+1)+' · '+(text || '附件').slice(0,160),() => {
      sheet.close();
      const target = source === historyPrompts && current === s && find();
      if (!target?.isConnected) { notice('对话已更新，请重新选择'); return; }
      s.follow = false;
      target.scrollIntoView({block:'start'});
    },'item prompt-link'));
  }
});
function historyRows(s, messages) {
  const rows = [], calls = new Map();
  for (const m of messages) {
    if (m.role === 'tool') {
      const call = calls.get(m.toolCallId);
      if (call) Object.assign(call, {result:m.content,purpose:m.purpose,status:m.status,durationMs:m.durationMs});
    } else if (m.role === 'tool_call') rows.push(m);
    else if (m.role === 'user' || m.role === 'assistant') {
      if (m.content || m.hasAttachments) rows.push(m);
      for (const call of m.toolCalls || []) {
        const tool = {role:'tool_call',name:call.name,args:call.arguments};
        calls.set(call.id,tool);
        rows.push(tool);
      }
    }
    if (m.turn) rows.push({role:'turn',turn:m.turn});
    else if (m.roundStats) {
      const t = m.roundStats;
      rows.push({role:'turn',turn:{time:t.completedAt || '',duration:t.durationMs && Math.ceil(t.durationMs/1000)+'s',
        steps:t.steps,input:short(t.inputTokens),output:short(t.outputTokens)}});
    }
  }
  const history = $('history');
  history.replaceChildren();
  let end = rows.length;
  historyPrompts = [];
  rows.forEach((m,index) => {
    if (m.role !== 'user') return;
    historyPrompts.push({text:m.content,find:() => {
      if (index < end) {
        history.querySelector('.more')?.remove();
        earlier(index);
      }
      return history.querySelector('[data-prompt="'+index+'"]');
    }});
  });
  // A phone returning from the background reloads its snapshot. Keep the
  // same first row so the saved scroll offset still refers to the same text.
  function earlier(start = Math.max(0,end-80)) {
    s.historyStart = start;
    const elements = rows.slice(start,end).map((m,i) => {
      const el = row(m);
      if (m.role === 'user') el.dataset.prompt = start+i;
      return el;
    });
    const batch = groupedRows(elements);
    for (let i=batch.length;i>0;i-=256) history.prepend(...batch.slice(Math.max(0,i-256),i));
    end = start;
    if (end) {
      const more = button('查看更早消息',() => {
        const height = chat.scrollHeight;
        more.remove();
        earlier();
        chat.scrollTop += chat.scrollHeight-height;
      },'copy more');
      history.prepend(more);
    }
  }
  const latest = Math.max(0,end-80);
  earlier(s.follow ? latest : Math.min(s.historyStart ?? latest,latest));
}

// One authenticated SSE stream serves all sessions. Only the changed live
// rows are patched each frame. Never replay a POST on reconnect.
let liveRows = [];
function renderLive(s) {
  const box = $('live');
  $('prompts').hidden = !historyPrompts.length && !s.live.some(m => m.role === 'user');
  let regroup = liveRows.length !== s.live.length;
  for (const [index,m] of s.live.entries()) {
    const old = liveRows[index];
    if (old?.message === m && !m.dirty) continue;
    if (old?.message === m && m.pending && m.role === 'tool_call') {
      toolCard(m,old);
    } else if (old?.message === m && m.writing) {
      const text = old.firstChild;
      text.appendData(m.content.slice(text.length));
    } else {
      const el = row(m);
      el.message = m;
      if (old?.open && old.message === m) el.open = true;
      if (old?.message !== m || old.classList.contains('completed') !== el.classList.contains('completed')) regroup = true;
      if (old) old.replaceWith(el);
      liveRows[index] = el;
    }
    m.dirty = false;
  }
  liveRows.length = s.live.length;
  if (regroup) {
    const rows = groupedRows(liveRows);
    const keep = new Set(rows);
    for (const el of Array.from(box.children)) if (!keep.has(el)) el.remove();
    for (const [index,el] of rows.entries()) {
      if (box.children[index] !== el) box.insertBefore(el,box.children[index] || null);
    }
  }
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
  s.status = m.pending ? '' : '正在工作…';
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
const shortcuts = [
  ['继续','继续'],
  ['说人话','请说人话，去掉套话和术语，直接讲结论和原因。'],
  ['代码审查','请审查当前工作区最近的改动，指出真实缺陷与回归风险。'],
  ['保持代码整洁','请清理这轮改动中的调试残留、死代码和多余注释，保留无关代码。'],
  ['记录教训','请总结这一轮中值得复用的教训，维护 LESSONS.md 索引和 .ally/lessons/ 中对应的正文。'],
  ['记录项目结论','请把本轮已确认、长期有用的结论补充到合适的项目文档，排除猜测和凭据。'],
  ['提交并推送','请检查改动并提交，然后推送到远端。']
];
function quickMessages(withPhotos = false) {
  openSheet(withPhotos ? '添加' : '快捷消息');
  if (withPhotos) {
    panel.append(button('选择图片或拍照',() => {
      sheet.close();
      $('files').click();
    },'primary'),node('div','note','快捷消息'));
  }
  for (const [label,text] of shortcuts) panel.append(button(label,() => {
    sheet.close();
    draft.value += (draft.value ? '\n' : '') + text;
    draft.oninput();
    draft.focus();
  }));
}
bind('add',() => quickMessages(true));

function renderPhotos() {
  const s = current, box = $('photos');
  box.replaceChildren();
  if (!s) return;
  for (const photo of s.photos) {
    const remove = button('',() => {
      if (s.sending) return;
      s.photos = s.photos.filter(p => p !== photo);
      s.retry = null;
      renderPhotos();
      renderControls();
    },'photo');
    remove.ariaLabel = '移除 '+photo.input.name;
    remove.append(photo.preview,node('span','','×'));
    box.append(remove);
  }
  if (s.preparing) box.append(node('small','','处理图片中…'));
}
// Encode sequentially and keep previews small. No file paths, persistent
// storage or changes to the page's image source policy are needed.
async function preparePhoto(file) {
  const bitmap = await createImageBitmap(file);
  const canvas = node('canvas'), ctx = canvas.getContext('2d');
  try {
    const longest = Math.max(bitmap.width,bitmap.height);
    const draw = size => {
      const scale = Math.min(1,size/longest);
      canvas.width = Math.max(1,Math.round(bitmap.width*scale));
      canvas.height = Math.max(1,Math.round(bitmap.height*scale));
      ctx.fillStyle = '#fff';
      ctx.fillRect(0,0,canvas.width,canvas.height);
      ctx.drawImage(bitmap,0,0,canvas.width,canvas.height);
    };
    draw(1920);
    let dataUrl = canvas.toDataURL('image/jpeg',0.86);
    if (dataUrl.length > 1800000) {
      draw(1440);
      dataUrl = canvas.toDataURL('image/jpeg',0.78);
    }
    draw(128);
    const padding = dataUrl.endsWith('==') ? 2 : dataUrl.endsWith('=') ? 1 : 0;
    const size = (dataUrl.length-dataUrl.indexOf(',')-1)*3/4-padding;
    return {preview:canvas,input:{name:file.name.replace(/\.[^.]+$/,'')+'.jpg',kind:'image',type:'image/jpeg',size,dataUrl}};
  } finally { bitmap.close(); }
}
async function addPhotos(files) {
  const s = current;
  if (!s || s.preparing || s.sending || !files.length) return;
  s.preparing = true;
  renderPhotos();
  renderControls();
  try {
    for (const file of files) {
      if (s.photos.length >= 4) { notice('每次最多添加 4 张图片'); break; }
      try {
        const photo = await preparePhoto(file);
        if (s.photos.reduce((n,p) => n+p.input.dataUrl.length,photo.input.dataUrl.length) > 4000000) {
          notice('图片总大小超限，请分批发送');
          break;
        }
        s.photos = [...s.photos,photo];
        s.retry = null;
      } catch { notice('无法读取图片，请尝试 JPEG 或 PNG'); }
    }
  } finally {
    s.preparing = false;
    if (s === current) { renderPhotos(); renderControls(); }
  }
}
$('files').onchange = e => {
  const files = Array.from(e.target.files);
  e.target.value = '';
  addPhotos(files);
};
draft.onpaste = e => {
  const images = Array.from(e.clipboardData.files).filter(f => f.type.startsWith('image/'));
  if (images.length) { e.preventDefault(); addPhotos(images); }
};

bind('send',async () => {
  const s = current, text = draft.value;
  // The server may have accepted a task even if the phone lost its response.
  // An explicit retry must reuse the original request, even during a live run.
  const retry = s.retry, run = retry ? '' : s.runId;
  if ($('send').disabled) return;
  const photos = s.photos;
  s.sending = true;
  s.follow = true;
  renderControls();
  const body = retry?.body || {message:text.trim()};
  if (!retry && photos.length) {
    body.attachments = photos.map(photo => photo.input);
    if (!body.message) body.message = '请查看图片';
  }
  if (!run && !retry) {
    body.modelId = modelFor(s).modelId;
    if (s.effort) body.reasoningEffort = s.effort;
  }
  const key = run ? null : retry?.key || crypto.getRandomValues(new Uint32Array(4)).join('-');
  try {
    if (body.attachments && new Blob([JSON.stringify(body)]).size > 4*1024*1024) {
      notice('消息超过 4 MB，请减少图片或文字');
      return;
    }
    const reply = await api(sessionPath(s)+'/messages'+(run?'?runId='+enc(run):''),body,'POST',{key});
    if (photos === s.photos) {
      s.photos = [];
      if (s === current) renderPhotos();
    }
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
      info.append(node('div','clip',title(s)),node('small','',workspaceName(s)+(s.runId && s.status ? ' · '+s.status : '')));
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
  const path = input('电脑上的工作区绝对路径',(current?.temporary ? '' : current?.workspace) || workspace || '');
  const label = input('会话名称（可选）');
  const create = button('新建会话',() => submit(false),'primary');
  const temp = button('临时工作区',() => submit(true),'chip');
  async function submit(temporary) {
    create.disabled = temp.disabled = true;
    try {
      const dir = temporary ? '' : path.value.trim();
      if (dir && !/^(?:\/|[a-z]:[\\/]|\\\\)/i.test(dir)) throw new Error('请填写电脑上的绝对路径');
      const entry = await api('/sessions',{title:label.value.trim(),workspace:dir,temporary});
      ++listVersion;
      const s = Object.assign(session(entry.id),{updatedAt:entry.createdAt,temporary},entry);
      if (here()) { select(s); draft.focus(); }
    } finally { create.disabled = temp.disabled = false; }
  }
  panel.append(label,path,create,temp);
  const recent = [...new Set([workspace,...[...sessions.values()].filter(s => !s.temporary)
    .sort((a,b) => b.updatedAt-a.updatedAt).map(s => s.workspace)].filter(Boolean))];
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
