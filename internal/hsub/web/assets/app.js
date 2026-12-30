'use strict';
/* hsub panel: plain JavaScript, no build step. Everything shown from the server is added as text (never as HTML). */
(function () {
  // ---------- text ----------
  const T = {
    en: {
      title: 'hsub', signin: 'Sign in', user: 'User name', password: 'Password', login_failed: 'Wrong user name or password',
      dashboard: 'Dashboard', users: 'Users', nodes: 'Nodes', inbounds: 'Inbounds', settings: 'Settings', logs: 'Logs', logout: 'Sign out',
      save: 'Save', cancel: 'Cancel', add: 'Add', edit: 'Edit', del: 'Delete', copy: 'Copy', copied: 'Copied', close: 'Close', search: 'Search',
      never: 'Never', none: 'None', yes: 'Yes', no: 'No', loading: 'Loading…', saved: 'Saved', refresh: 'Refresh', error: 'Error',
      nodes_up: 'Nodes up', users_total: 'Users', online: 'Online now', keys: 'Keys on the exits', traffic: 'Used this period', alerts: 'Alerts', no_alerts: 'All good: nothing needs attention.',
      enabled: 'Enabled', disabled: 'Disabled', expired: 'Expired', over: 'Over quota', state: 'State', name: 'Name', ptitle: 'Title', note: 'Note (only you see it)',
      used: 'Used', total_quota: 'Total quota (GB)', total_hint: 'For all inbounds together. 0 = no limit.', expires: 'Expires', expire_hint: 'The last day the user can connect (UTC).',
      reset: 'Reset the used data', r_none: 'Never', r_daily: 'Every day', r_weekly: 'Every week', r_monthly: 'Every month', reset_day: 'Day of the month (1-28)',
      mbit: 'Speed limit per key (Mbit/s)', mbit_hint: 'Applies to keys made from now on. 0 = none.', interval: 'Update interval (hours)', interval_hint: '0 = the default.',
      add_user: 'Add user', edit_user: 'Edit user', sub_link: 'Subscription link', qr: 'QR code', link_secret: 'This link is the user\'s secret: send it only to that user.',
      mirrors: 'Mirror links', reset_usage: 'Zero the used data', rotate: 'New link', rotate_confirm: 'The old link stops working. Make a new one?',
      reset_confirm: 'Zero the used data of this user on every exit now?', delete_user_confirm: 'Delete this user and revoke its keys on the exits?',
      keep_keys: 'Delete but keep the keys on the exits', no_users: 'No users yet.', no_inbounds: 'No inbounds yet: add a node first.', pick_inbounds: 'Inbounds this user gets',
      paths_hint: 'Paths (empty = all)', problem: 'Problem', st_ok: 'OK', st_cut: 'Cut', st_pending: 'Waiting', st_error: 'Error', lines: 'lines',
      add_node: 'Add node', node_name: 'Node name', join: 'Join string', join_hint: 'Made by "hstun-ctl node-agent install" on the node. It holds the node\'s token.', set_join: 'New join string',
      address: 'Address', agent: 'Agent', host: 'Host', reachable: 'Reachable', unreachable: 'Not reachable', enable: 'Enable', disable: 'Disable',
      remove_node_confirm: 'Remove this node?', force_node: 'Users still have inbounds on this node. Remove anyway? Their keys on it will NOT be revoked.',
      mode: 'Mode', listen: 'Listen', carriers: 'Carriers', udp: 'UDP', version: 'hstun', healthy: 'Healthy', sessions: 'Sessions', keys_n: 'Keys', paths: 'Paths',
      add_path: 'Add path', path_id: 'Id', path_addr: 'Address (host:port)', path_carriers: 'Carriers', path_edges: 'Edge IPs (ip:port, comma)', path_tls: 'TLS', path_label: 'Label',
      remove: 'Remove', no_sessions: 'Nobody is connected.', live: 'Connected now', since: 'Since', streams: 'Streams',
      sub_settings: 'Subscription', public_base: 'Public address of the subscription', public_hint: 'For example https://sub.example.org (no path).', default_title: 'Default title', announce: 'Announcement',
      announce_url: 'Announcement link (https)', announce_lang: 'Announcement in other languages (one per line: fa=text)', mirrors_label: 'Mirror addresses (one per line, https)',
      readonly: 'From the config file', pw_title: 'Change the panel password', pw_cur: 'Current password', pw_new: 'New password (10 characters or more)', pw_changed: 'Password changed',
      backup: 'Backup', backup_dl: 'Download the users file', backup_hint: 'It holds every subscription link and node token: keep it private.', restore: 'Restore from a file', restore_confirm: 'Replace all users and nodes with the file?',
      audit: 'Activity', reports: 'Phone reports', when: 'When', who: 'Who', what: 'What', target: 'Target', detail: 'Detail', no_reports: 'No reports in this time.', report_problems: 'Problems',
      language: 'Language', theme: 'Theme', session_end: 'You were signed out.', copy_failed: 'Copy failed: select the text and copy it by hand.',
    },
    fa: {
      title: 'hsub', signin: 'ورود', user: 'نام کاربری', password: 'گذرواژه', login_failed: 'نام کاربری یا گذرواژه اشتباه است',
      dashboard: 'داشبورد', users: 'کاربران', nodes: 'نودها', inbounds: 'اینباندها', settings: 'تنظیمات', logs: 'گزارش‌ها', logout: 'خروج',
      save: 'ذخیره', cancel: 'انصراف', add: 'افزودن', edit: 'ویرایش', del: 'حذف', copy: 'کپی', copied: 'کپی شد', close: 'بستن', search: 'جستجو',
      never: 'هرگز', none: 'ندارد', yes: 'بله', no: 'خیر', loading: 'در حال بارگذاری…', saved: 'ذخیره شد', refresh: 'تازه‌سازی', error: 'خطا',
      nodes_up: 'نودهای فعال', users_total: 'کاربران', online: 'آنلاین', keys: 'کلیدها روی خروجی‌ها', traffic: 'مصرف این دوره', alerts: 'هشدارها', no_alerts: 'همه‌چیز خوب است.',
      enabled: 'فعال', disabled: 'غیرفعال', expired: 'منقضی', over: 'سهمیه تمام شده', state: 'وضعیت', name: 'نام', ptitle: 'عنوان', note: 'یادداشت (فقط شما می‌بینید)',
      used: 'مصرف', total_quota: 'سهمیهٔ کل (گیگابایت)', total_hint: 'برای همهٔ اینباندها با هم. ۰ = بدون محدودیت.', expires: 'انقضا', expire_hint: 'آخرین روزی که کاربر می‌تواند وصل شود (UTC).',
      reset: 'صفر کردن مصرف', r_none: 'هرگز', r_daily: 'هر روز', r_weekly: 'هر هفته', r_monthly: 'هر ماه', reset_day: 'روز ماه (۱ تا ۲۸)',
      mbit: 'محدودیت سرعت هر کلید (مگابیت بر ثانیه)', mbit_hint: 'برای کلیدهایی که از این پس ساخته می‌شوند. ۰ = بدون محدودیت.', interval: 'فاصلهٔ به‌روزرسانی (ساعت)', interval_hint: '۰ = پیش‌فرض.',
      add_user: 'افزودن کاربر', edit_user: 'ویرایش کاربر', sub_link: 'لینک اشتراک', qr: 'کد QR', link_secret: 'این لینک رمز کاربر است: فقط برای همان کاربر بفرستید.',
      mirrors: 'لینک‌های جایگزین', reset_usage: 'صفر کردن مصرف', rotate: 'لینک جدید', rotate_confirm: 'لینک قبلی کار نخواهد کرد. لینک جدید ساخته شود؟',
      reset_confirm: 'مصرف این کاربر همین حالا روی همهٔ خروجی‌ها صفر شود؟', delete_user_confirm: 'این کاربر حذف و کلیدهایش روی خروجی‌ها لغو شود؟',
      keep_keys: 'حذف اما کلیدها روی خروجی‌ها بمانند', no_users: 'هنوز کاربری نیست.', no_inbounds: 'هنوز اینباندی نیست: اول یک نود اضافه کنید.', pick_inbounds: 'اینباندهای این کاربر',
      paths_hint: 'مسیرها (خالی = همه)', problem: 'مشکل', st_ok: 'سالم', st_cut: 'قطع', st_pending: 'در انتظار', st_error: 'خطا', lines: 'خط',
      add_node: 'افزودن نود', node_name: 'نام نود', join: 'رشتهٔ اتصال', join_hint: 'با «hstun-ctl node-agent install» روی نود ساخته می‌شود و توکن نود در آن است.', set_join: 'رشتهٔ اتصال جدید',
      address: 'نشانی', agent: 'عامل', host: 'میزبان', reachable: 'در دسترس', unreachable: 'در دسترس نیست', enable: 'فعال کردن', disable: 'غیرفعال کردن',
      remove_node_confirm: 'این نود حذف شود؟', force_node: 'هنوز کاربرانی روی این نود اینباند دارند. باز هم حذف شود؟ کلیدهایشان روی آن لغو نخواهد شد.',
      mode: 'حالت', listen: 'گوش‌دادن', carriers: 'حامل‌ها', udp: 'UDP', version: 'hstun', healthy: 'سالم', sessions: 'نشست‌ها', keys_n: 'کلیدها', paths: 'مسیرها',
      add_path: 'افزودن مسیر', path_id: 'شناسه', path_addr: 'نشانی (host:port)', path_carriers: 'حامل‌ها', path_edges: 'آی‌پی‌های لبه (ip:port، با کاما)', path_tls: 'TLS', path_label: 'برچسب',
      remove: 'حذف', no_sessions: 'کسی وصل نیست.', live: 'متصل‌ها', since: 'از', streams: 'جریان‌ها',
      sub_settings: 'اشتراک', public_base: 'نشانی عمومی اشتراک', public_hint: 'مثلاً https://sub.example.org (بدون مسیر).', default_title: 'عنوان پیش‌فرض', announce: 'اعلان',
      announce_url: 'لینک اعلان (https)', announce_lang: 'اعلان به زبان‌های دیگر (هر خط: fa=متن)', mirrors_label: 'نشانی‌های جایگزین (هر خط یکی، https)',
      readonly: 'از فایل پیکربندی', pw_title: 'تغییر گذرواژهٔ پنل', pw_cur: 'گذرواژهٔ فعلی', pw_new: 'گذرواژهٔ جدید (حداقل ۱۰ نویسه)', pw_changed: 'گذرواژه تغییر کرد',
      backup: 'پشتیبان', backup_dl: 'دریافت فایل کاربران', backup_hint: 'همهٔ لینک‌های اشتراک و توکن نودها در آن است: خصوصی نگه دارید.', restore: 'بازگردانی از فایل', restore_confirm: 'همهٔ کاربران و نودها با فایل جایگزین شوند؟',
      audit: 'فعالیت‌ها', reports: 'گزارش گوشی‌ها', when: 'زمان', who: 'چه کسی', what: 'چه کاری', target: 'هدف', detail: 'جزئیات', no_reports: 'در این بازه گزارشی نیست.', report_problems: 'مشکلات',
      language: 'زبان', theme: 'پوسته', session_end: 'از حساب خارج شدید.', copy_failed: 'کپی نشد: متن را انتخاب و دستی کپی کنید.',
    },
  };
  let lang = localStorage.getItem('lang') || ((navigator.language || 'en').toLowerCase().startsWith('fa') ? 'fa' : 'en');
  const t = (k) => (T[lang] && T[lang][k]) || T.en[k] || k;
  function applyLang() {
    document.documentElement.lang = lang;
    document.documentElement.dir = lang === 'fa' ? 'rtl' : 'ltr';
  }
  function applyTheme() {
    let th = localStorage.getItem('theme');
    if (!th) th = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
    document.documentElement.setAttribute('data-theme', th);
  }

  // ---------- helpers ----------
  function h(tag, props, ...kids) {
    const e = document.createElement(tag);
    for (const [k, v] of Object.entries(props || {})) {
      if (v == null || v === false) continue;
      if (k === 'class') e.className = v;
      else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
      else if (k === 'value') e.value = v;
      else if (k === 'checked') e.checked = true;
      else if (v === true) e.setAttribute(k, '');
      else e.setAttribute(k, v);
    }
    for (const kid of kids.flat(Infinity)) {
      if (kid == null || kid === false) continue;
      e.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
    }
    return e;
  }
  const $app = document.getElementById('app');
  function fmtBytes(n) {
    n = Number(n) || 0;
    const u = ['B', 'kB', 'MB', 'GB', 'TB'];
    let i = 0;
    while (n >= 1000 && i < u.length - 1) { n /= 1000; i++; }
    return (i === 0 ? n.toFixed(0) : n.toFixed(n < 10 ? 2 : 1)) + ' ' + u[i];
  }
  function fmtDate(sec) {
    if (!sec) return t('never');
    return new Date(sec * 1000).toISOString().slice(0, 10);
  }
  function fmtTime(sec) { return new Date(sec * 1000).toISOString().replace('T', ' ').slice(0, 19); }
  function toast(msg, isErr) {
    const e = h('div', { class: 'toast' + (isErr ? ' err' : '') }, msg);
    document.body.append(e);
    setTimeout(() => e.remove(), isErr ? 7000 : 2500);
  }
  function badge(kind, text) { return h('span', { class: 'badge ' + kind }, text); }
  function stateBadge(s) {
    return ({ enabled: badge('ok', t('enabled')), disabled: badge('mute', t('disabled')), expired: badge('err', t('expired')), over: badge('warn', t('over')) })[s] || badge('mute', s);
  }
  function attachBadge(s) {
    return ({ ok: 'ok', cut: 'warn', pending: 'mute', error: 'err' })[s] || 'mute';
  }

  // ---------- api ----------
  let csrf = '';
  let bgMode = false; // true while the refresh timer is fetching
  let me = '';
  let version = '';
  async function api(method, path, body, background) {
    const opt = { method, headers: { 'X-CSRF-Token': csrf }, credentials: 'same-origin' };
    if (background || bgMode) opt.headers['X-Hsub-Background'] = '1'; // the refresh timer must not keep a login alive
    if (body !== undefined) { opt.headers['Content-Type'] = 'application/json'; opt.body = typeof body === 'string' ? body : JSON.stringify(body); }
    const r = await fetch('api/' + path, opt);
    let data = null;
    const ct = r.headers.get('content-type') || '';
    if (ct.includes('json')) data = await r.json();
    if (r.status === 401 && path !== 'login') { me = ''; showLogin(t('session_end')); throw new Error('login'); }
    if (!r.ok) throw new Error((data && data.error) || ('HTTP ' + r.status));
    return data;
  }

  // ---------- modal ----------
  function modal(title, body, foot) {
    const bg = h('div', { class: 'modal-bg', onmousedown: (e) => { if (e.target === bg) close(); } });
    const close = () => bg.remove();
    const card = h('div', { class: 'card modal' }, h('h3', {}, title), body, foot ? h('div', { class: 'foot' }, foot(close)) : null);
    bg.append(card);
    document.body.append(bg);
    return { close, card };
  }
  function confirmBox(text, onYes, yesLabel) {
    modal(text, h('div'), (close) => [
      h('button', { class: 'btn', onclick: close }, t('cancel')),
      h('button', { class: 'btn danger', onclick: () => { close(); onYes(); } }, yesLabel || t('yes')),
    ]);
  }
  const modalOpen = () => !!document.querySelector('.modal-bg');

  // ---------- login ----------
  function showLogin(msg) {
    applyLang();
    const u = h('input', { type: 'text', autocomplete: 'username', autofocus: true });
    const p = h('input', { type: 'password', autocomplete: 'current-password' });
    const err = h('div', { class: 'err-text' }, msg || '');
    const go = async (e) => {
      e.preventDefault();
      err.textContent = '';
      try {
        const d = await api('POST', 'login', { user: u.value, password: p.value });
        csrf = d.csrf; me = d.user; version = d.version;
        start();
      } catch (ex) { err.textContent = ex.message === 'wrong user name or password' ? t('login_failed') : ex.message; }
    };
    $app.replaceChildren(h('div', { class: 'center' }, h('form', { class: 'card login', onsubmit: go },
      h('h1', {}, 'hstun'), h('label', { class: 'f' }, h('span', {}, t('user')), u), h('label', { class: 'f' }, h('span', {}, t('password')), p), err,
      h('button', { class: 'btn primary', type: 'submit' }, t('signin')),
      h('div', { class: 'row' }, langBtn(() => showLogin(msg)), themeBtn()))));
  }
  function langBtn(after) {
    return h('button', { class: 'btn small', type: 'button', onclick: () => { lang = lang === 'fa' ? 'en' : 'fa'; localStorage.setItem('lang', lang); applyLang(); after(); } }, lang === 'fa' ? 'English' : 'فارسی');
  }
  function themeBtn() {
    return h('button', { class: 'btn small', type: 'button', onclick: () => {
      const cur = document.documentElement.getAttribute('data-theme');
      localStorage.setItem('theme', cur === 'dark' ? 'light' : 'dark'); applyTheme();
    } }, '◐');
  }

  // ---------- shell and router ----------
  const pages = {};
  let current = '';
  let timer = null;
  function route() { return (location.hash.replace(/^#\/?/, '') || 'dashboard').split('/')[0]; }
  function start() {
    applyLang(); applyTheme();
    const nav = h('nav', { class: 'nav' }, ['dashboard', 'users', 'nodes', 'inbounds', 'settings', 'logs'].map((k) => h('a', { href: '#/' + k, 'data-k': k }, t(k))));
    const main = h('main', { class: 'main', id: 'main' });
    $app.replaceChildren(h('div', { class: 'shell' },
      h('aside', { class: 'side' }, h('div', { class: 'brand' }, 'hstun', h('small', {}, version)), nav, h('div', { class: 'grow' }),
        h('div', { class: 'row' }, langBtn(start), themeBtn(), h('button', { class: 'btn small', onclick: async () => { try { await api('POST', 'logout'); } catch (e) {} me = ''; showLogin(); } }, t('logout')))),
      main));
    render();
  }
  async function render() {
    const k = pages[route()] ? route() : 'dashboard';
    current = k;
    document.querySelectorAll('.nav a').forEach((a) => a.classList.toggle('on', a.dataset.k === k));
    const main = document.getElementById('main');
    if (!main) return;
    clearInterval(timer);
    timer = null;
    // the timer is set before the page is fetched, so two quick renders cannot leave an old one running; the settings page is never
    // refreshed by itself (it holds text that is being typed)
    if (k !== 'settings') {
      timer = setInterval(async () => {
        const m = document.getElementById('main');
        if (!m || current !== k || modalOpen() || document.activeElement.matches('input,textarea,select')) return;
        bgMode = true;
        try { await pages[k](m, true); } catch (e) { /* the next tick tries again */ } finally { bgMode = false; }
      }, 15000);
    }
    try { await pages[k](main, false); } catch (e) { if (e.message !== 'login') main.replaceChildren(h('div', { class: 'err-text' }, e.message)); }
  }
  window.addEventListener('hashchange', () => { if (me) render(); });
  function top(title, ...actions) { return h('div', { class: 'top' }, h('h2', {}, title), actions); }
  function mount(main, ...kids) { main.replaceChildren(...kids.flat(Infinity).filter(Boolean)); }

  // ---------- dashboard ----------
  pages.dashboard = async (main) => {
    const d = await api('GET', 'dashboard');
    const stat = (n, l) => h('div', { class: 'card stat' }, h('div', { class: 'n' }, n), h('div', { class: 'l' }, l));
    mount(main, top(t('dashboard'), h('button', { class: 'btn', onclick: () => render() }, t('refresh'))),
      h('div', { class: 'grid' },
        stat(d.nodes.up + ' / ' + d.nodes.total, t('nodes_up')),
        stat(d.users.Total, t('users_total') + ' · ' + d.users.Enabled + ' ' + t('enabled').toLowerCase()),
        stat(d.online, t('online')),
        stat(d.keys, t('keys')),
        stat('↑ ' + fmtBytes(d.up) + '  ↓ ' + fmtBytes(d.down), t('traffic'))),
      h('h3', {}, t('alerts')),
      d.alerts.length ? h('div', { class: 'alerts' }, d.alerts.map((a) => h('div', { class: 'alert ' + a.level }, a.text))) : h('div', { class: 'small-text' }, t('no_alerts')));
  };

  // ---------- users ----------
  let userFilter = '';
  pages.users = async (main) => {
    const [ud, idata] = await Promise.all([api('GET', 'users'), api('GET', 'inbounds')]);
    const q = h('input', { type: 'search', placeholder: t('search'), value: userFilter, oninput: (e) => { userFilter = e.target.value; fill(); } });
    const tbody = h('tbody');
    const fill = () => {
      const f = userFilter.toLowerCase();
      const rows = ud.users.filter((u) => !f || u.name.toLowerCase().includes(f) || (u.title || '').toLowerCase().includes(f));
      tbody.replaceChildren(...rows.map((u) => userRow(u, idata.inbounds)));
      if (!rows.length) tbody.append(h('tr', {}, h('td', { colspan: 7, class: 'small-text' }, t('no_users'))));
    };
    fill();
    mount(main, top(t('users'), q, h('button', { class: 'btn primary', onclick: () => userForm(null, idata.inbounds) }, '+ ' + t('add_user'))),
      h('div', { class: 'card tablewrap' }, h('table', {},
        h('thead', {}, h('tr', {}, ['name', 'state', 'inbounds', 'used', 'expires', 'online', ''].map((k) => h('th', {}, k ? t(k) : '')))), tbody)));
  };
  function usageBar(u) {
    const used = u.up + u.down;
    if (!u.total) return h('div', {}, fmtBytes(used), h('span', { class: 'small-text' }, ' / ∞'));
    const pct = Math.min(100, Math.round(used * 100 / u.total));
    const bar = h('div', { class: 'bar' + (pct >= 100 ? ' err' : pct >= 90 ? ' warn' : '') }, h('i'));
    bar.firstChild.style.width = pct + '%';
    return h('div', {}, h('div', { class: 'small-text' }, fmtBytes(used) + ' / ' + fmtBytes(u.total)), bar);
  }
  function userRow(u, inbounds) {
    return h('tr', {},
      h('td', {}, h('b', {}, u.name), u.title ? h('div', { class: 'small-text' }, u.title) : null),
      h('td', {}, stateBadge(u.state)),
      h('td', {}, u.attach.length ? u.attach.map((a) => h('span', { class: 'chip' + (a.state === 'error' ? ' err' : ''), title: a.err || a.state }, a.node + '/' + a.inbound)) : h('span', { class: 'small-text' }, t('none'))),
      h('td', {}, usageBar(u)),
      h('td', {}, fmtDate(u.expire)),
      h('td', {}, u.online || ''),
      h('td', {}, h('div', { class: 'row' },
        h('button', { class: 'btn small', onclick: () => linkBox(u.name) }, t('sub_link')),
        h('button', { class: 'btn small', onclick: () => userForm(u, inbounds) }, t('edit')))));
  }
  function userForm(u, inbounds) {
    const isNew = !u;
    const v = u || { name: '', title: '', note: '', enabled: true, expire: 0, total: 0, reset: 'none', reset_day: 0, mbit: 0, interval: 0, attach: [] };
    const f = {
      name: h('input', { type: 'text', value: v.name, disabled: !isNew, maxlength: 64 }),
      title: h('input', { type: 'text', value: v.title }),
      note: h('input', { type: 'text', value: v.note }),
      enabled: h('input', { type: 'checkbox', checked: v.enabled }),
      expire: h('input', { type: 'date', value: v.expire ? fmtDate(v.expire) : '' }),
      total: h('input', { type: 'number', min: 0, step: 'any', value: v.total ? (v.total / 1e9).toString() : '0' }),
      reset: h('select', {}, ['none', 'daily', 'weekly', 'monthly'].map((r) => h('option', { value: r, selected: (v.reset || 'none') === r }, t('r_' + r)))),
      reset_day: h('input', { type: 'number', min: 0, max: 28, value: v.reset_day || 0 }),
      mbit: h('input', { type: 'number', min: 0, value: v.mbit || 0 }),
      interval: h('input', { type: 'number', min: 0, value: v.interval || 0 }),
    };
    f.reset.value = v.reset || 'none';
    const picks = [];
    const have = new Map(v.attach.map((a) => [a.node + '/' + a.inbound, a]));
    const byNode = {};
    inbounds.forEach((i) => { (byNode[i.node] = byNode[i.node] || []).push(i); });
    // an attached inbound that its node no longer reports must still be shown, so it can be taken off
    v.attach.forEach((a) => { if (!inbounds.some((i) => i.node === a.node && i.id === a.inbound)) (byNode[a.node] = byNode[a.node] || []).push({ node: a.node, id: a.inbound, missing: true }); });
    const pickBox = h('div', { class: 'ibpick' });
    Object.keys(byNode).sort().forEach((node) => {
      byNode[node].forEach((i) => {
        const key = node + '/' + i.id;
        const cur = have.get(key);
        const cb = h('input', { type: 'checkbox', checked: !!cur });
        const paths = h('input', { type: 'text', placeholder: t('paths_hint'), value: cur ? cur.paths.join(',') : '' });
        picks.push({ node, id: i.id, cb, paths });
        pickBox.append(h('div', { class: 'r' }, cb, h('label', {}, h('b', {}, key), i.mode ? h('span', { class: 'small-text' }, '  ' + i.mode) : null, i.missing ? h('span', { class: 'chip err' }, '?') : null)),
          h('div', { class: 'r' }, h('span'), paths));
      });
    });
    if (!picks.length) pickBox.append(h('div', { class: 'small-text' }, t('no_inbounds')));
    const err = h('div', { class: 'err-text' });
    const lab = (k, el, hint) => h('label', { class: 'f' }, h('span', {}, t(k)), el, hint ? h('span', { class: 'hint' }, t(hint)) : null);
    const body = h('div', { class: 'form' },
      lab('name', f.name), lab('ptitle', f.title), lab('note', f.note),
      h('label', { class: 'switch' }, f.enabled, t('enabled')),
      lab('expires', f.expire, 'expire_hint'), lab('total_quota', f.total, 'total_hint'),
      lab('reset', f.reset), lab('reset_day', f.reset_day), lab('mbit', f.mbit, 'mbit_hint'), lab('interval', f.interval, 'interval_hint'),
      h('div', { class: 'wide' }, h('b', {}, t('pick_inbounds')), pickBox), h('div', { class: 'wide' }, err));
    const del = () => confirmBox(t('delete_user_confirm') + ' ' + v.name, async () => {
      try { await api('DELETE', 'users/' + encodeURIComponent(v.name)); toast(t('saved')); m.close(); render(); } catch (e) { toast(e.message, true); }
    }, t('del'));
    const m = modal(isNew ? t('add_user') : t('edit_user') + ': ' + v.name, body, (close) => [
      !isNew ? h('button', { class: 'btn danger', onclick: del }, t('del')) : null,
      !isNew ? h('button', { class: 'btn', onclick: () => confirmBox(t('reset_confirm'), async () => { try { await api('POST', 'users/' + encodeURIComponent(v.name) + '/reset-usage'); toast(t('saved')); } catch (e) { toast(e.message, true); } }) }, t('reset_usage')) : null,
      h('button', { class: 'btn', onclick: close }, t('cancel')),
      h('button', { class: 'btn primary', onclick: async () => {
        err.textContent = '';
        const days = f.expire.value ? Math.floor(Date.parse(f.expire.value + 'T23:59:59Z') / 1000) : 0;
        const body = {
          title: f.title.value, note: f.note.value, enabled: f.enabled.checked, expire: days, total: Math.round(Number(f.total.value || 0) * 1e9),
          reset: f.reset.value, reset_day: Number(f.reset_day.value || 0), mbit: Number(f.mbit.value || 0), interval: Number(f.interval.value || 0),
          attach: picks.filter((p) => p.cb.checked).map((p) => ({ node: p.node, inbound: p.id, paths: p.paths.value.split(',').map((s) => s.trim()).filter(Boolean) })),
        };
        try {
          if (isNew) { body.name = f.name.value.trim(); await api('POST', 'users', body); } else await api('PUT', 'users/' + encodeURIComponent(v.name), body);
          toast(t('saved')); close(); render();
        } catch (e) { err.textContent = e.message; }
      } }, t('save')),
    ]);
  }
  async function linkBox(name) {
    let u;
    try { u = await api('GET', 'users/' + encodeURIComponent(name)); } catch (e) { toast(e.message, true); return; }
    const copyBtn = (text) => h('button', { class: 'btn small', onclick: async () => {
      try { await navigator.clipboard.writeText(text); toast(t('copied')); } catch (e) { toast(t('copy_failed'), true); }
    } }, t('copy'));
    const line = (url) => h('div', { class: 'row' }, h('input', { type: 'text', readonly: true, value: url, class: 'mono' }), copyBtn(url));
    const body = h('div', { class: 'cards' }, h('div', { class: 'small-text' }, t('link_secret')), line(u.url),
      u.url.startsWith('http') ? h('img', { class: 'qr', alt: t('qr'), src: 'api/users/' + encodeURIComponent(name) + '/qr.svg?' + Date.now() }) : null,
      u.mirrors && u.mirrors.length ? h('div', {}, h('b', {}, t('mirrors')), u.mirrors.map((m) => line(m))) : null);
    modal(t('sub_link') + ': ' + name, body, (close) => [
      h('button', { class: 'btn', onclick: () => confirmBox(t('rotate_confirm'), async () => { try { await api('POST', 'users/' + encodeURIComponent(name) + '/rotate-token'); close(); linkBox(name); } catch (e) { toast(e.message, true); } }) }, t('rotate')),
      h('button', { class: 'btn primary', onclick: close }, t('close')),
    ]);
  }

  // ---------- nodes ----------
  pages.nodes = async (main) => {
    const d = await api('GET', 'nodes');
    const rows = d.nodes.map((n) => h('tr', {},
      h('td', {}, h('span', { class: 'dot ' + (n.enabled ? (n.ok ? 'ok' : 'err') : '') }), h('b', {}, n.name)),
      h('td', { class: 'mono' }, n.addr),
      h('td', {}, n.enabled ? (n.ok ? t('reachable') : h('span', { class: 'err-text' }, t('unreachable') + ': ' + n.error)) : badge('mute', t('disabled'))),
      h('td', {}, n.agent ? n.agent + (n.host ? ' · ' + n.host : '') : ''),
      h('td', {}, n.inbounds.length), h('td', {}, n.users),
      h('td', {}, h('div', { class: 'row' },
        h('button', { class: 'btn small', onclick: async () => { try { await api('PUT', 'nodes/' + encodeURIComponent(n.name), { enabled: !n.enabled }); render(); } catch (e) { toast(e.message, true); } } }, n.enabled ? t('disable') : t('enable')),
        h('button', { class: 'btn small', onclick: () => nodeJoinForm(n) }, t('set_join')),
        h('button', { class: 'btn small danger', onclick: () => removeNode(n) }, t('remove'))))));
    mount(main, top(t('nodes'), h('button', { class: 'btn primary', onclick: () => nodeJoinForm(null) }, '+ ' + t('add_node'))),
      h('div', { class: 'card tablewrap' }, h('table', {}, h('thead', {}, h('tr', {}, [t('name'), t('address'), t('state'), t('agent'), t('inbounds'), t('users'), ''].map((x) => h('th', {}, x)))), h('tbody', {}, rows))));
  };
  function nodeJoinForm(n) {
    const name = h('input', { type: 'text', value: n ? n.name : '', disabled: !!n, maxlength: 24 });
    const join = h('textarea', { placeholder: 'hsub-node:…', spellcheck: 'false', autocomplete: 'off' });
    const err = h('div', { class: 'err-text' });
    modal(n ? t('set_join') + ': ' + n.name : t('add_node'), h('div', { class: 'form' },
      h('label', { class: 'f' }, h('span', {}, t('node_name')), name), h('label', { class: 'f wide' }, h('span', {}, t('join')), join, h('span', { class: 'hint' }, t('join_hint'))), h('div', { class: 'wide' }, err)),
      (close) => [h('button', { class: 'btn', onclick: close }, t('cancel')), h('button', { class: 'btn primary', onclick: async () => {
        err.textContent = '';
        try {
          if (n) await api('PUT', 'nodes/' + encodeURIComponent(n.name), { join: join.value.trim() });
          else await api('POST', 'nodes', { name: name.value.trim(), join: join.value.trim() });
          toast(t('saved')); close(); render();
        } catch (e) { err.textContent = e.message; }
      } }, t('save'))]);
  }
  function removeNode(n) {
    confirmBox(t('remove_node_confirm') + ' ' + n.name, async () => {
      try { await api('DELETE', 'nodes/' + encodeURIComponent(n.name)); render(); } catch (e) {
        if (/used by/.test(e.message)) confirmBox(t('force_node') + '\n' + e.message, async () => { try { await api('DELETE', 'nodes/' + encodeURIComponent(n.name) + '?force=1'); render(); } catch (e2) { toast(e2.message, true); } }, t('remove'));
        else toast(e.message, true);
      }
    }, t('remove'));
  }

  // ---------- inbounds ----------
  pages.inbounds = async (main) => {
    const d = await api('GET', 'inbounds');
    const cards = d.inbounds.map((i) => {
      const kv = (k, v) => h('div', {}, h('b', {}, k), v === '' || v == null ? '–' : v);
      const paths = h('table', {}, h('thead', {}, h('tr', {}, [t('path_id'), t('address'), t('path_tls'), t('path_carriers'), t('path_edges'), t('path_label'), ''].map((x) => h('th', {}, x)))),
        h('tbody', {}, (i.paths || []).map((p) => h('tr', {}, h('td', { class: 'mono' }, p.id), h('td', { class: 'mono' }, p.address), h('td', {}, p.tls), h('td', {}, (p.carriers || []).join(',')),
          h('td', { class: 'mono small-text' }, (p.edges || []).join(', ')), h('td', {}, p.label),
          h('td', {}, h('button', { class: 'btn small danger', onclick: () => confirmBox(t('remove') + ' ' + p.id + '?', async () => { try { await api('DELETE', 'inbounds/' + encodeURIComponent(i.node) + '/' + encodeURIComponent(i.id) + '/paths/' + encodeURIComponent(p.id)); render(); } catch (e) { toast(e.message, true); } }, t('remove')) }, t('remove')))))));
      return h('div', { class: 'card ib' },
        h('div', { class: 'row' }, h('h3', {}, i.node + '/' + i.id), i.healthy ? badge('ok', t('healthy')) : badge('err', t('error')), h('span', { class: 'right row' },
          h('button', { class: 'btn small', onclick: () => sessionsBox(i) }, t('live') + ' (' + i.sessions + ')'),
          h('button', { class: 'btn small', onclick: () => pathForm(i) }, '+ ' + t('add_path')))),
        h('div', { class: 'kv' }, kv(t('mode'), i.mode), kv(t('listen'), i.listen), kv(t('carriers'), (i.carriers || []).join(', ')), kv(t('udp'), i.udp), kv(t('version'), i.version),
          kv(t('keys_n'), i.users), kv(t('sessions'), i.sessions)),
        i.error ? h('div', { class: 'err-text' }, i.error) : null, h('div', { class: 'tablewrap' }, paths));
    });
    mount(main, top(t('inbounds'), h('button', { class: 'btn', onclick: () => render() }, t('refresh'))), h('div', { class: 'cards' }, cards.length ? cards : h('div', { class: 'small-text' }, t('no_inbounds'))));
  };
  async function sessionsBox(i) {
    let d;
    try { d = await api('GET', 'inbounds/' + encodeURIComponent(i.node) + '/' + encodeURIComponent(i.id) + '/sessions'); } catch (e) { toast(e.message, true); return; }
    modal(t('live') + ': ' + i.node + '/' + i.id, d.sessions.length ? h('div', { class: 'tablewrap' }, h('table', {}, h('thead', {}, h('tr', {}, [t('name'), t('path_carriers'), 'IP', t('since'), t('streams')].map((x) => h('th', {}, x)))),
      h('tbody', {}, d.sessions.map((s) => h('tr', {}, h('td', {}, s.name), h('td', {}, s.carrier), h('td', { class: 'mono' }, s.ip), h('td', {}, s.since.replace('T', ' ').slice(0, 19)), h('td', {}, s.streams)))))) : h('div', { class: 'small-text' }, t('no_sessions')),
      (close) => [h('button', { class: 'btn primary', onclick: close }, t('close'))]);
  }
  function pathForm(i) {
    const f = { id: h('input', { type: 'text', maxlength: 16 }), addr: h('input', { type: 'text' }), car: h('input', { type: 'text', value: 'chunk' }), edges: h('input', { type: 'text' }),
      tls: h('select', {}, h('option', { value: 'system' }, 'system'), h('option', { value: 'spki' }, 'spki')), label: h('input', { type: 'text', maxlength: 24 }) };
    const err = h('div', { class: 'err-text' });
    const lab = (k, el) => h('label', { class: 'f' }, h('span', {}, t(k)), el);
    modal(t('add_path') + ': ' + i.node + '/' + i.id, h('div', { class: 'form' }, lab('path_id', f.id), lab('path_addr', f.addr), lab('path_carriers', f.car), lab('path_edges', f.edges), lab('path_tls', f.tls), lab('path_label', f.label), h('div', { class: 'wide' }, err)),
      (close) => [h('button', { class: 'btn', onclick: close }, t('cancel')), h('button', { class: 'btn primary', onclick: async () => {
        err.textContent = '';
        const split = (s) => s.split(',').map((x) => x.trim()).filter(Boolean);
        try { await api('POST', 'inbounds/' + encodeURIComponent(i.node) + '/' + encodeURIComponent(i.id) + '/paths', { id: f.id.value.trim(), address: f.addr.value.trim(), carriers: split(f.car.value), edges: split(f.edges.value), tls: f.tls.value, label: f.label.value.trim() }); toast(t('saved')); close(); render(); }
        catch (e) { err.textContent = e.message; }
      } }, t('save'))]);
  }

  // ---------- settings ----------
  pages.settings = async (main) => {
    const s = await api('GET', 'settings');
    const langText = Object.entries(s.announce_lang).map(([k, v]) => k + '=' + v).join('\n');
    const f = {
      public_base: h('input', { type: 'text', value: s.public_base }), default_title: h('input', { type: 'text', value: s.default_title }),
      default_interval: h('input', { type: 'number', min: 1, value: s.default_interval }), announce: h('input', { type: 'text', value: s.announce, maxlength: 280 }),
      announce_url: h('input', { type: 'text', value: s.announce_url }), announce_lang: h('textarea', {}, langText), mirrors: h('textarea', {}, (s.mirrors || []).join('\n')),
    };
    const err = h('div', { class: 'err-text' });
    const lab = (k, el, hint, wide) => h('label', { class: 'f' + (wide ? ' wide' : '') }, h('span', {}, t(k)), el, hint ? h('span', { class: 'hint' }, t(hint)) : null);
    const save = async () => {
      err.textContent = '';
      const al = {};
      for (const line of f.announce_lang.value.split('\n')) { const i = line.indexOf('='); if (i > 0) al[line.slice(0, i).trim()] = line.slice(i + 1).trim(); }
      try {
        await api('PUT', 'settings', { public_base: f.public_base.value.trim(), default_title: f.default_title.value.trim(), default_interval: Number(f.default_interval.value), announce: f.announce.value.trim(),
          announce_url: f.announce_url.value.trim(), announce_lang: al, mirrors: f.mirrors.value.split('\n').map((x) => x.trim()).filter(Boolean) });
        toast(t('saved'));
      } catch (e) { err.textContent = e.message; }
    };
    const pw = { cur: h('input', { type: 'password', autocomplete: 'current-password' }), nw: h('input', { type: 'password', autocomplete: 'new-password' }) };
    const pwErr = h('div', { class: 'err-text' });
    const file = h('input', { type: 'file', accept: 'application/json,.json' });
    const ro = (k, v) => h('div', {}, h('b', {}, k), h('span', { class: 'mono' }, v));
    mount(main, top(t('settings')),
      h('div', { class: 'cards' },
        h('div', { class: 'card' }, h('h3', {}, t('sub_settings')), h('div', { class: 'form' },
          lab('public_base', f.public_base, 'public_hint'), lab('default_title', f.default_title), lab('interval', f.default_interval), lab('announce', f.announce, null, true),
          lab('announce_url', f.announce_url), lab('announce_lang', f.announce_lang, null, true), lab('mirrors_label', f.mirrors, null, true),
          h('div', { class: 'wide' }, err), h('div', { class: 'wide' }, h('button', { class: 'btn primary', onclick: save }, t('save'))))),
        h('div', { class: 'card' }, h('h3', {}, t('readonly')), h('div', { class: 'kv' },
          ro('base_path', '/' + s.base_path + '/'), ro('listen', s.listen), ro('panel listen', s.panel_listen), ro('reconcile_interval', s.reconcile), ro('reports', String(s.reports)), ro('settings_file', s.settings_file))),
        h('div', { class: 'card' }, h('h3', {}, t('pw_title')), h('div', { class: 'form' }, lab('pw_cur', pw.cur), lab('pw_new', pw.nw), h('div', { class: 'wide' }, pwErr),
          h('div', { class: 'wide' }, h('button', { class: 'btn', onclick: async () => {
            pwErr.textContent = '';
            try { await api('POST', 'password', { current: pw.cur.value, new: pw.nw.value }); pw.cur.value = pw.nw.value = ''; toast(t('pw_changed')); } catch (e) { pwErr.textContent = e.message; }
          } }, t('save'))))),
        h('div', { class: 'card' }, h('h3', {}, t('backup')), h('div', { class: 'small-text' }, t('backup_hint')), h('div', { class: 'row' },
          h('a', { class: 'btn', href: 'api/backup', download: '' }, t('backup_dl')), file,
          h('button', { class: 'btn danger', onclick: () => {
            if (!file.files[0]) return;
            confirmBox(t('restore_confirm'), async () => {
              try { const txt = await file.files[0].text(); const r = await api('POST', 'restore', txt); toast(t('saved') + ': ' + r.users + ' / ' + r.nodes); } catch (e) { toast(e.message, true); }
            });
          } }, t('restore'))))));
  };

  // ---------- logs ----------
  let logTab = 'audit';
  pages.logs = async (main) => {
    const tabs = h('div', { class: 'row' }, ['audit', 'reports'].map((k) => h('button', { class: 'btn' + (logTab === k ? ' primary' : ''), onclick: () => { logTab = k; render(); } }, t(k))));
    let body;
    if (logTab === 'audit') {
      const d = await api('GET', 'audit?n=300');
      body = h('div', { class: 'card tablewrap' }, h('table', {}, h('thead', {}, h('tr', {}, [t('when'), t('who'), t('what'), t('target'), t('detail'), 'IP'].map((x) => h('th', {}, x)))),
        h('tbody', {}, d.entries.map((e) => h('tr', {}, h('td', { class: 'mono' }, fmtTime(e.t)), h('td', {}, e.user), h('td', {}, e.action), h('td', {}, e.target || ''), h('td', {}, e.detail || ''), h('td', { class: 'mono' }, e.ip))))));
    } else {
      const d = await api('GET', 'reports?since=168h');
      const names = Object.keys(d.problems || {});
      body = h('div', { class: 'cards' }, !d.enabled || !d.summaries.length ? h('div', { class: 'small-text' }, t('no_reports')) : null,
        names.length ? h('div', { class: 'card' }, h('h3', {}, t('report_problems')), names.map((n) => h('div', {}, h('b', {}, n), h('ul', {}, d.problems[n].map((p) => h('li', {}, p)))))) : null,
        (d.summaries || []).map((s) => h('div', { class: 'card' }, h('b', {}, s.user), ' ', h('span', { class: 'small-text' }, JSON.stringify({ reports: s.reports, app: s.app }).slice(0, 200)))));
    }
    mount(main, top(t('logs')), tabs, h('div', { class: 'small-text' }, ' '), body);
  };

  // ---------- boot ----------
  applyLang(); applyTheme();
  (async () => {
    try {
      const d = await api('GET', 'me');
      version = d.version;
      if (d.user) { me = d.user; csrf = d.csrf; start(); } else showLogin();
    } catch (e) { showLogin(); }
  })();
})();
