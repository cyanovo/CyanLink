/* CyanLink 面板前端：单页应用，无第三方依赖。
 * 密码学由 crypto.js（与本文件同源加载）提供，登录过程密码不出浏览器。 */
(function () {
  'use strict';

  var $app = document.getElementById('app');
  var state = { me: null, timer: null, dash: null, device: null };

  var ROLE = { admin: '管理员', user: '普通用户' };
  var STATUS = {
    online: ['online', '运行中'],
    pending: ['pending', '建立中'],
    offline: ['offline', '离线'],
    error: ['error', '异常'],
    disabled: ['offline', '已停用']
  };

  var LOGO = '<svg viewBox="0 0 64 64" fill="none" aria-hidden="true"><rect width="64" height="64" rx="14" fill="#0f172a"/><path d="M18 40c0-8 6-14 14-14 4 0 8 2 10 5l-6 4c-1-2-2-3-4-3-4 0-7 3-7 8s3 8 7 8c2 0 4-1 5-3l6 4c-2 3-6 5-11 5-8 0-14-6-14-14z" fill="#22d3ee"/><circle cx="46" cy="24" r="4" fill="#22d3ee"/></svg>';

  // ---------- 工具 ----------
  function esc(s) {
    return String(s === null || s === undefined ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function fmtBytes(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + ' B';
    var units = ['KB', 'MB', 'GB', 'TB'];
    var i = -1;
    do { n /= 1024; i++; } while (n >= 1024 && i < units.length - 1);
    return (n >= 100 ? n.toFixed(0) : n.toFixed(1)) + ' ' + units[i];
  }
  function fmtDuration(sec) {
    sec = Math.max(0, Number(sec) || 0);
    var d = Math.floor(sec / 86400);
    var h = Math.floor((sec % 86400) / 3600);
    var m = Math.floor((sec % 3600) / 60);
    if (d > 0) return d + ' 天 ' + h + ' 小时';
    if (h > 0) return h + ' 小时 ' + m + ' 分';
    return m + ' 分 ' + (sec % 60) + ' 秒';
  }
  function fmtTime(unix) {
    if (!unix) return '—';
    var d = new Date(unix * 1000);
    var p = function (x) { return x < 10 ? '0' + x : '' + x; };
    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }
  function fmtAgo(unix) {
    if (!unix) return '—';
    var s = Math.max(0, Math.floor(Date.now() / 1000) - unix);
    if (s < 60) return '刚刚';
    if (s < 3600) return Math.floor(s / 60) + ' 分钟前';
    if (s < 86400) return Math.floor(s / 3600) + ' 小时前';
    return fmtTime(unix);
  }
  async function api(method, path, body) {
    var res = await fetch(path, {
      method: method,
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', 'X-Requested-With': 'CyanLink' },
      body: body === undefined ? undefined : JSON.stringify(body)
    });
    var j = null;
    try { j = await res.json(); } catch (e) { /* ignore */ }
    if (!j) throw new Error('服务器返回异常（HTTP ' + res.status + '）');
    if (!j.ok) { var err = new Error(j.error || ('HTTP ' + res.status)); err.status = res.status; throw err; }
    return j.data;
  }
  function toast(msg, type) {
    var wrap = document.querySelector('.toast-wrap');
    if (!wrap) {
      wrap = document.createElement('div');
      wrap.className = 'toast-wrap';
      document.body.appendChild(wrap);
    }
    var t = document.createElement('div');
    t.className = 'toast ' + (type || '');
    t.textContent = msg;
    wrap.appendChild(t);
    setTimeout(function () { t.remove(); }, 4200);
  }
  function busy(btn, on, text) {
    if (!btn) return;
    if (on) {
      btn.dataset.raw = btn.textContent;
      btn.disabled = true;
      btn.innerHTML = '<span class="spinner"></span>' + esc(text || '处理中…');
    } else {
      btn.disabled = false;
      btn.textContent = btn.dataset.raw || '提交';
    }
  }
  async function copyText(t) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(t);
        return true;
      }
    } catch (e) { /* fallthrough */ }
    var ta = document.createElement('textarea');
    ta.value = t;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    var ok = false;
    try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
    ta.remove();
    return ok;
  }
  function closeModal() {
    Array.prototype.forEach.call(document.querySelectorAll('.modal-backdrop'), function (x) { x.remove(); });
  }
  function openModal(title, bodyHtml) {
    closeModal();
    var wrap = document.createElement('div');
    wrap.className = 'modal-backdrop';
    wrap.innerHTML = '<div class="modal"><div class="modal-head"><span>' + esc(title) +
      '</span><button class="btn link" data-close type="button">✕</button></div>' +
      '<div class="modal-body">' + bodyHtml + '</div></div>';
    document.body.appendChild(wrap);
    wrap.addEventListener('click', function (e) { if (e.target === wrap) closeModal(); });
    wrap.querySelector('[data-close]').addEventListener('click', closeModal);
    return wrap;
  }

  function stopPolling() {
    if (state.timer) { clearInterval(state.timer); state.timer = null; }
  }

  // ---------- 界面骨架 ----------
  function shell(active, content, sub) {
    stopPolling();
    var nav = '';
    if (state.me) {
      nav = '<nav class="nav">' +
        '<a href="/" class="' + (active === 'dash' ? 'active' : '') + '">控制台</a>' +
        (state.me.role === 'admin' ? '<a href="/admin" class="' + (active === 'admin' ? 'active' : '') + '">账号管理</a>' : '') +
        '<a href="/account" class="' + (active === 'account' ? 'active' : '') + '">我的账号</a>' +
        '</nav>';
    }
    var userbox = '';
    if (state.me) {
      userbox = '<div class="userbox"><span class="name"><b>' + esc(state.me.username) + '</b> · ' +
        esc(ROLE[state.me.role] || state.me.role) + '</span><button class="btn sm" id="logout-btn" type="button">退出</button></div>';
    }
    $app.innerHTML =
      '<header class="topbar">' +
      '<a class="brand" href="/">' + LOGO + '<span>CyanLink</span><small>青链内网穿透</small></a>' +
      nav + userbox +
      '</header>' +
      '<main class="container">' + content + '</main>' +
      (sub ? '<div class="footer">' + sub + '</div>' : '');
    var lo = document.getElementById('logout-btn');
    if (lo) lo.addEventListener('click', async function () {
      try { await api('POST', '/api/auth/logout', {}); } catch (e) { /* ignore */ }
      location.href = '/';
    });
  }

  // ---------- 登录 ----------
  function loginView(opt) {
    opt = opt || {};
    stopPolling();
    var next = opt.next || (location.pathname + location.search);
    var lastUser = '';
    try { lastUser = localStorage.getItem('cyanlink.lastUser') || ''; } catch (e) { /* ignore */ }
    $app.innerHTML =
      '<div class="auth"><div class="auth-card">' +
      '<div class="auth-mark">' + LOGO + '</div>' +
      '<h1>登录 CyanLink</h1>' +
      '<p class="sub">' + (opt.deviceCode
        ? '登录后将授权这台电脑使用内网穿透'
        : '青链内网穿透 · 控制台') + '</p>' +
      '<div id="login-err"></div>' +
      '<form id="login-form" autocomplete="on">' +
      '<div class="field"><label for="u">用户名</label><input id="u" name="username" required autocomplete="username" value="' + esc(lastUser) + '"></div>' +
      '<div class="field"><label for="p">密码</label><input id="p" name="password" type="password" required autocomplete="current-password"></div>' +
      '<button class="btn primary" id="login-btn" type="submit">登录</button>' +
      '</form>' +
      '<div class="auth-foot">密码不会上传：浏览器先做 PBKDF2 派生，再发一次性校验值。<br>' +
      '首次登录约需 1–2 秒完成本地加密计算。</div>' +
      '</div></div>';

    var form = document.getElementById('login-form');
    var btn = document.getElementById('login-btn');
    var errBox = document.getElementById('login-err');
    document.getElementById('u').focus();
    form.addEventListener('submit', async function (ev) {
      ev.preventDefault();
      errBox.innerHTML = '';
      var u = document.getElementById('u').value.trim();
      var p = document.getElementById('p').value;
      if (!u || !p) return;
      busy(btn, true, '正在校验密码…');
      try {
        var ch = await api('POST', '/api/auth/challenge', { username: u });
        var verifier = CyanCrypto.deriveVerifier(p, ch.salt, ch.iter);
        var proof = CyanCrypto.prove(verifier, ch.nonce);
        await api('POST', '/api/auth/login', { username: u, nonce: ch.nonce, proof: proof });
        try { localStorage.setItem('cyanlink.lastUser', u); } catch (e) { /* ignore */ }
        var target = new URLSearchParams(location.search).get('next') || next;
        if (target && target !== '/') {
          location.href = target;
        } else {
          location.href = '/';
        }
      } catch (e) {
        errBox.innerHTML = '<div class="form-error">' + esc(e.message || '登录失败') + '</div>';
        busy(btn, false);
      }
    });
  }

  // ---------- 设备授权 ----------
  async function deviceView() {
    var code = (new URLSearchParams(location.search).get('code') || '').toUpperCase().trim();
    if (!code) {
      shell('', '<div class="card card-body">授权链接不完整：缺少 code 参数。请回到启动器重新点击「登录」。</div>');
      return;
    }
    if (!state.me) {
      loginView({ deviceCode: code });
      return;
    }
    var info;
    try {
      info = await api('POST', '/api/device/info', { user_code: code });
    } catch (e) {
      shell('', '<div class="card card-body">' +
        '<h2 class="mt-0 h-lg">授权码无效</h2>' +
        '<div class="form-error">' + esc(e.message) + '</div>' +
        '<p class="muted">请回到 Windows 启动器，重新点击「登录」获取新的授权码。</p>' +
        '<a class="btn" href="/">返回控制台</a></div>');
      return;
    }
    var statusText = { pending: '等待确认', approved: '已允许', denied: '已拒绝' }[info.status] || info.status;
    shell('', '<div class="card device-card"><div class="card-head"><h2>设备登录授权</h2>' +
      '<span class="hint">' + esc(statusText) + '</span></div>' +
      '<div class="card-body">' +
      '<p class="muted mt-0">有一台电脑请求使用你的账号登录内网穿透：</p>' +
      '<div class="device-name">' + esc(info.client_name) + '</div>' +
      '<div class="device-ip">来源 IP：' + esc(info.client_ip) + '</div>' +
      '<div class="device-code">' + esc(code) + '</div>' +
      '<div class="notice' + (info.status === 'approved' ? '' : ' warn') + '">' +
      (info.status === 'approved' ? '这个授权码已经允许过，启动器会自动完成登录。' :
        '如果你刚才没有在启动器里点击登录，请不要允许。授权码将在 ' +
        Math.max(0, Math.floor(info.expires_in / 60)) + ' 分钟后过期。') + '</div>' +
      '<div id="device-actions" class="actions">' +
      (info.status === 'pending'
        ? '<button class="btn primary" id="allow-btn" type="button">允许登录</button>' +
          '<button class="btn danger" id="deny-btn" type="button">拒绝</button>'
        : '') +
      '</div></div></div>');

    var allow = document.getElementById('allow-btn');
    var deny = document.getElementById('deny-btn');
    if (allow) allow.addEventListener('click', async function () {
      busy(allow, true, '正在授权…');
      try {
        await api('POST', '/api/device/approve', { user_code: code, allow: true });
        shell('', '<div class="card device-card"><div class="card-body center-box">' +
          '<h2 class="h-xl">已允许登录</h2>' +
          '<p class="muted">请回到 Windows 启动器，它会自动完成登录并连接。</p>' +
          '<a class="btn primary" href="/">进入控制台</a></div></div>');
      } catch (e) {
        busy(allow, false);
        toast(e.message, 'err');
      }
    });
    if (deny) deny.addEventListener('click', async function () {
      busy(deny, true, '正在拒绝…');
      try {
        await api('POST', '/api/device/approve', { user_code: code, allow: false });
        shell('', '<div class="card device-card"><div class="card-body center-box">' +
          '<h2 class="h-xl">已拒绝登录</h2>' +
          '<p class="muted">启动器会提示授权被拒绝。</p><a class="btn" href="/">返回</a></div></div>');
      } catch (e) {
        busy(deny, false);
        toast(e.message, 'err');
      }
    });
  }

  // ---------- 控制台 ----------
  function dashboardView() {
    shell('dash',
      '<div class="page-head"><div><h1>控制台</h1>' +
      '<p>公网端口 <span class="mono">' + esc(state.me.username) + '</span> 的穿透状态 · 每 5 秒自动刷新</p></div>' +
      '<button class="btn" id="refresh-btn" type="button">立即刷新</button></div>' +
      '<div class="stats" id="stats"></div>' +
      '<div class="card"><div class="card-head"><h2>穿透列表</h2>' +
      '<span class="hint" id="tunnel-hint"></span></div><div id="tunnels"></div></div>' +
      '<div class="footer">在 Windows 启动器里添加/删除穿透，这里会实时显示。</div>');
    document.getElementById('refresh-btn').addEventListener('click', function () { refreshDashboard(false); });
    refreshDashboard(true);
    state.timer = setInterval(function () { refreshDashboard(false); }, 5000);
  }

  async function refreshDashboard(first) {
    var d;
    try {
      d = await api('GET', '/api/dashboard');
    } catch (e) {
      if (e.status === 401) { location.href = '/'; return; }
      if (first) {
        var t = document.getElementById('tunnels');
        if (t) t.innerHTML = '<div class="empty"><div class="big">加载失败</div>' + esc(e.message) + '</div>';
      }
      return;
    }
    state.dash = d;
    var s = d.server;
    var range = s.port_range || [9000, 9999];
    document.getElementById('stats').innerHTML =
      stat('在线穿透', d.tunnels.length, '条') +
      stat('在线客户端', s.online_clients, '台') +
      stat('服务器内存', s.rss_mb, 'MB') +
      stat('运行时长', fmtDuration(s.uptime), '') +
      stat('端口范围', range[0] + '–' + range[1], '') +
      stat('版本', esc(s.version), '');
    paintTunnels(d);
  }

  function stat(label, value, unit) {
    return '<div class="stat"><div class="label">' + esc(label) + '</div>' +
      '<div class="value">' + esc(value) + (unit ? '<small>' + esc(unit) + '</small>' : '') + '</div></div>';
  }

  function paintTunnels(d) {
    var isAdmin = state.me && state.me.role === 'admin';
    var hint = document.getElementById('tunnel-hint');
    if (hint) hint.textContent = isAdmin ? '管理员视角：显示所有账号的穿透' : '';
    var box = document.getElementById('tunnels');
    if (!box) return;
    if (!d.tunnels.length) {
      box.innerHTML = '<div class="empty"><div class="big">还没有穿透</div>' +
        '在 Windows 启动器里点「添加穿透」，选择本地端口和公网端口即可。<br>' +
        '<span class="cmd">本地 8080 → http://' + esc(d.server.public_host) + ':9000</span></div>';
      return;
    }
    var rows = d.tunnels.map(function (t) {
      var st = STATUS[t.online ? 'online' : 'offline'] || ['offline', '离线'];
      var canClose = isAdmin || (state.me && state.me.username === t.user);
      return '<tr>' +
        '<td class="mono"><a href="' + esc(t.public_url) + '" target="_blank" rel="noreferrer">:' + t.remote_port + '</a>' +
        '<div class="muted sub-url">' + esc(t.public_url.replace(/^http:\/\//, '')) + '</div></td>' +
        '<td class="mono">:' + t.local_port + '</td>' +
        (isAdmin ? '<td>' + esc(t.user) + '</td>' : '') +
        '<td>' + esc(t.client_name || '—') + '<div class="muted mono sub-url">' + esc(t.client_ip || '') + '</div></td>' +
        '<td class="right mono">' + t.conns + '</td>' +
        '<td class="right mono">↓ ' + fmtBytes(t.bytes_in) + '<br>↑ ' + fmtBytes(t.bytes_out) + '</td>' +
        '<td><span class="badge ' + st[0] + '"><span class="dot"></span>' + st[1] + '</span></td>' +
        '<td class="actions">' +
        '<button class="btn sm" data-copy="' + esc(t.public_url) + '" type="button">复制地址</button>' +
        (canClose ? '<button class="btn sm danger" data-close="' + t.remote_port + '" type="button">断开</button>' : '') +
        '</td></tr>';
    }).join('');
    box.innerHTML = '<div class="table-wrap"><table><thead><tr>' +
      '<th>公网端口</th><th>本地端口</th>' + (isAdmin ? '<th>账号</th>' : '') +
      '<th>客户端</th><th class="right">连接数</th><th class="right">流量</th><th>状态</th><th>操作</th>' +
      '</tr></thead><tbody>' + rows + '</tbody></table></div>';

    Array.prototype.forEach.call(box.querySelectorAll('[data-copy]'), function (b) {
      b.addEventListener('click', async function () {
        var ok = await copyText(b.dataset.copy);
        toast(ok ? '已复制：' + b.dataset.copy : '复制失败，请手动选择', ok ? 'ok' : 'err');
      });
    });
    Array.prototype.forEach.call(box.querySelectorAll('[data-close]'), function (b) {
      b.addEventListener('click', async function () {
        if (!window.confirm('确定断开公网端口 :' + b.dataset.close + ' 吗？启动器里这条穿透会变成异常，可重新启用。')) return;
        try {
          await api('POST', '/api/tunnels/close', { port: Number(b.dataset.close) });
          toast('已断开', 'ok');
          refreshDashboard(false);
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  // ---------- 账号自助 ----------
  function accountView() {
    shell('account',
      '<div class="page-head"><div><h1>我的账号</h1><p>当前登录：<b>' + esc(state.me.username) + '</b>（' +
      esc(ROLE[state.me.role] || state.me.role) + '）</p></div></div>' +
      '<div class="card card-narrow"><div class="card-head"><h2>修改密码</h2></div>' +
      '<div class="card-body">' +
      '<div id="pw-err"></div>' +
      '<form id="pw-form">' +
      '<div class="field"><label>原密码</label><input id="old-pw" type="password" required autocomplete="current-password"></div>' +
      '<div class="field"><label>新密码</label><input id="new-pw" type="password" required minlength="8" autocomplete="new-password" placeholder="至少 8 位">' +
      '<div class="help">修改后其他已登录的设备不会被强制下线；如怀疑泄露请在「账号管理」里吊销令牌。</div></div>' +
      '<div class="field"><label>确认新密码</label><input id="new-pw2" type="password" required minlength="8" autocomplete="new-password"></div>' +
      '<button class="btn primary" id="pw-btn" type="submit">保存新密码</button>' +
      '</form></div></div>');

    var form = document.getElementById('pw-form');
    var errBox = document.getElementById('pw-err');
    var btn = document.getElementById('pw-btn');
    form.addEventListener('submit', async function (ev) {
      ev.preventDefault();
      errBox.innerHTML = '';
      var oldPw = document.getElementById('old-pw').value;
      var np = document.getElementById('new-pw').value;
      var np2 = document.getElementById('new-pw2').value;
      if (np.length < 8) { errBox.innerHTML = '<div class="form-error">新密码至少 8 位</div>'; return; }
      if (np !== np2) { errBox.innerHTML = '<div class="form-error">两次输入的新密码不一致</div>'; return; }
      busy(btn, true, '正在校验…');
      try {
        var ch = await api('POST', '/api/auth/challenge', { username: state.me.username });
        var verifier = CyanCrypto.deriveVerifier(oldPw, ch.salt, ch.iter);
        var proof = CyanCrypto.prove(verifier, ch.nonce);
        var salt = CyanCrypto.randomHex(16);
        var nv = CyanCrypto.deriveVerifier(np, salt, ch.iter);
        await api('POST', '/api/account/password', { nonce: ch.nonce, proof: proof, salt: salt, verifier: nv, iter: ch.iter });
        toast('密码已更新', 'ok');
        form.reset();
      } catch (e) {
        errBox.innerHTML = '<div class="form-error">' + esc(e.message) + '</div>';
      }
      busy(btn, false);
    });
  }

  // ---------- 账号管理 ----------
  async function adminView() {
    shell('admin',
      '<div class="page-head"><div><h1>账号管理</h1><p>新建用户、重置密码、吊销登录设备</p></div>' +
      '<button class="btn primary" id="add-user-btn" type="button">新建账号</button></div>' +
      '<div class="card mb-20"><div class="card-head"><h2>账号</h2><span class="hint" id="users-hint"></span></div><div id="users"></div></div>' +
      '<div class="card"><div class="card-head"><h2>已登录设备（令牌）</h2><span class="hint">吊销后对应启动器会掉线</span></div><div id="tokens"></div></div>');
    document.getElementById('add-user-btn').addEventListener('click', addUserModal);
    await refreshAdmin();
  }

  async function refreshAdmin() {
    var users, tokens;
    try {
      users = await api('GET', '/api/admin/users');
      tokens = await api('GET', '/api/admin/tokens');
    } catch (e) {
      if (e.status === 401) { location.href = '/'; return; }
      toast(e.message, 'err');
      return;
    }
    paintUsers(users.users);
    paintTokens(tokens.tokens);
  }

  function paintUsers(list) {
    var box = document.getElementById('users');
    if (!box) return;
    var hint = document.getElementById('users-hint');
    if (hint) hint.textContent = list.length + ' 个账号';
    var rows = list.map(function (u) {
      var isSelf = u.username === state.me.username;
      return '<tr>' +
        '<td class="strong">' + esc(u.username) + (isSelf ? ' <span class="muted">(你)</span>' : '') + '</td>' +
        '<td><span class="badge ' + (u.role === 'admin' ? 'admin' : 'offline') + '">' + esc(ROLE[u.role] || u.role) + '</span></td>' +
        '<td>' + (u.disabled
          ? '<span class="badge error"><span class="dot"></span>已禁用</span>'
          : '<span class="badge online"><span class="dot"></span>正常</span>') + '</td>' +
        '<td class="muted">' + fmtTime(u.created) + '</td>' +
        '<td class="actions">' +
        '<button class="btn sm" data-reset="' + esc(u.username) + '" type="button">重置密码</button>' +
        (isSelf ? '' : '<button class="btn sm ' + (u.disabled ? '' : 'danger') + '" data-disable="' + esc(u.username) + '" data-disabled="' + (u.disabled ? '1' : '0') + '" type="button">' + (u.disabled ? '启用' : '禁用') + '</button>') +
        (isSelf ? '' : '<button class="btn sm danger" data-del="' + esc(u.username) + '" type="button">删除</button>') +
        '</td></tr>';
    }).join('');
    box.innerHTML = '<div class="table-wrap"><table><thead><tr><th>用户名</th><th>角色</th><th>状态</th><th>创建时间</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div>';

    Array.prototype.forEach.call(box.querySelectorAll('[data-reset]'), function (b) {
      b.addEventListener('click', function () { resetPasswordModal(b.dataset.reset); });
    });
    Array.prototype.forEach.call(box.querySelectorAll('[data-disable]'), function (b) {
      b.addEventListener('click', async function () {
        var to = b.dataset.disabled === '1';
        try {
          await api('POST', '/api/admin/users/disabled', { username: b.dataset.disable, disabled: !to });
          toast(!to ? '已禁用并踢下线' : '已启用', 'ok');
          refreshAdmin();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
    Array.prototype.forEach.call(box.querySelectorAll('[data-del]'), function (b) {
      b.addEventListener('click', async function () {
        if (!window.confirm('确定删除账号「' + b.dataset.del + '」？该账号的令牌和穿透会一并失效。')) return;
        try {
          await api('DELETE', '/api/admin/users/' + encodeURIComponent(b.dataset.del));
          toast('已删除', 'ok');
          refreshAdmin();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  function paintTokens(list) {
    var box = document.getElementById('tokens');
    if (!box) return;
    if (!list.length) {
      box.innerHTML = '<div class="empty">还没有任何设备登录</div>';
      return;
    }
    var rows = list.map(function (t) {
      return '<tr>' +
        '<td>' + esc(t.user) + '</td>' +
        '<td>' + esc(t.name || '—') + '</td>' +
        '<td class="muted">' + fmtTime(t.created) + '</td>' +
        '<td class="muted">' + fmtAgo(t.last_used) + '</td>' +
        '<td class="muted">' + fmtTime(t.expires) + '</td>' +
        '<td><button class="btn sm danger" data-revoke="' + esc(t.id) + '" type="button">吊销</button></td>' +
        '</tr>';
    }).join('');
    box.innerHTML = '<div class="table-wrap"><table><thead><tr><th>账号</th><th>设备</th><th>创建</th><th>最近使用</th><th>过期</th><th>操作</th></tr></thead><tbody>' + rows + '</tbody></table></div>';
    Array.prototype.forEach.call(box.querySelectorAll('[data-revoke]'), function (b) {
      b.addEventListener('click', async function () {
        if (!window.confirm('吊销后该设备的启动器会掉线，需要重新登录。确定？')) return;
        try {
          await api('POST', '/api/admin/tokens/revoke', { id: b.dataset.revoke });
          toast('已吊销', 'ok');
          refreshAdmin();
        } catch (e) { toast(e.message, 'err'); }
      });
    });
  }

  function addUserModal() {
    var m = openModal('新建账号',
      '<div id="modal-err"></div>' +
      '<div class="field"><label>用户名</label><input id="nu-user" placeholder="2–32 位字母/数字/下划线"></div>' +
      '<div class="field"><label>角色</label><select id="nu-role"><option value="user">普通用户</option><option value="admin">管理员</option></select></div>' +
      '<div class="field"><label>初始密码</label><input id="nu-pw" type="password" placeholder="至少 8 位"><div class="help">密码同样不会上传，只发送派生值。</div></div>' +
      '<div class="actions actions-end"><button class="btn" data-cancel type="button">取消</button>' +
      '<button class="btn primary" id="nu-ok" type="button">创建</button></div>');
    m.querySelector('[data-cancel]').addEventListener('click', closeModal);
    var ok = m.querySelector('#nu-ok');
    var errBox = m.querySelector('#modal-err');
    ok.addEventListener('click', async function () {
      errBox.innerHTML = '';
      var u = m.querySelector('#nu-user').value.trim();
      var role = m.querySelector('#nu-role').value;
      var pw = m.querySelector('#nu-pw').value;
      if (!u) { errBox.innerHTML = '<div class="form-error">请输入用户名</div>'; return; }
      if (pw.length < 8) { errBox.innerHTML = '<div class="form-error">密码至少 8 位</div>'; return; }
      busy(ok, true, '正在创建…');
      try {
        var salt = CyanCrypto.randomHex(16);
        var iter = 60000;
        var verifier = CyanCrypto.deriveVerifier(pw, salt, iter);
        await api('POST', '/api/admin/users', { username: u, role: role, salt: salt, verifier: verifier, iter: iter });
        closeModal();
        toast('账号已创建', 'ok');
        refreshAdmin();
      } catch (e) {
        errBox.innerHTML = '<div class="form-error">' + esc(e.message) + '</div>';
        busy(ok, false);
      }
    });
  }

  function resetPasswordModal(username) {
    var m = openModal('重置密码：' + username,
      '<div id="modal-err"></div>' +
      '<div class="field"><label>新密码</label><input id="rp-pw" type="password" placeholder="至少 8 位">' +
      '<div class="help">重置后该账号的全部登录令牌会被吊销、在线设备立即掉线。</div></div>' +
      '<div class="actions actions-end"><button class="btn" data-cancel type="button">取消</button>' +
      '<button class="btn primary" id="rp-ok" type="button">重置</button></div>');
    m.querySelector('[data-cancel]').addEventListener('click', closeModal);
    var ok = m.querySelector('#rp-ok');
    var errBox = m.querySelector('#modal-err');
    ok.addEventListener('click', async function () {
      errBox.innerHTML = '';
      var pw = m.querySelector('#rp-pw').value;
      if (pw.length < 8) { errBox.innerHTML = '<div class="form-error">密码至少 8 位</div>'; return; }
      busy(ok, true, '正在重置…');
      try {
        var salt = CyanCrypto.randomHex(16);
        var iter = 60000;
        var verifier = CyanCrypto.deriveVerifier(pw, salt, iter);
        await api('POST', '/api/admin/users/password', { username: username, salt: salt, verifier: verifier, iter: iter });
        closeModal();
        toast('密码已重置', 'ok');
        refreshAdmin();
      } catch (e) {
        errBox.innerHTML = '<div class="form-error">' + esc(e.message) + '</div>';
        busy(ok, false);
      }
    });
  }

  // ---------- 启动 ----------
  async function boot() {
    try { state.me = await api('GET', '/api/me'); } catch (e) { state.me = null; }
    var path = location.pathname;
    if (path === '/device') { deviceView(); return; }
    if (!state.me) { loginView(); return; }
    if (path === '/admin') { adminView(); return; }
    if (path === '/account') { accountView(); return; }
    dashboardView();
  }

  boot();
})();
