'use strict';

function isSettingsPage() { return !!document.getElementById('settings-page'); }

// AltGraph, which types \ [ ] ? on AZERTY and QWERTZ, reports as Ctrl+Alt on Windows.
function chorded(e) {
  return (e.ctrlKey || e.metaKey || e.altKey) && !e.getModifierState('AltGraph');
}

// Each header names what a request is scoped to, its value read when the
// request leaves; a 409 that carries one back means the page is stale.
var scopeHeaders = {};

function pageHeaders() {
  var headers = {'Content-Type': 'application/x-www-form-urlencoded', 'X-CSRF-Token': getCSRFToken()};
  Object.keys(scopeHeaders).forEach(function(name) {
    var value = scopeHeaders[name]();
    if (value) headers[name] = value;
  });
  return headers;
}

function staleAnswer(res) {
  return Object.keys(scopeHeaders).some(function(name) { return res.headers.get(name); });
}

// opts: method (POST), hx (sends HX-Request), okStatus (the one success
// status), dialogId (closed on OK), onOK(res), flashId (gets the error
// body), failMsg, onErr(text) (instead of the flash), catchMsg (the
// network-failure text for the flash or onErr; with neither, the page
// notice says the server did not answer), onDone (when the page notice
// takes the answer).
function postForm(url, params, opts) {
  opts = opts || {};
  var body = params instanceof URLSearchParams ? params : new URLSearchParams(params || {});
  body.append('_csrf', getCSRFToken());
  var headers = pageHeaders();
  if (opts.hx) headers['HX-Request'] = 'true';
  var flash = opts.flashId ? document.getElementById(opts.flashId) : null;
  var p = fetch(url, {
    method: opts.method || 'POST',
    headers: headers,
    body: body.toString()
  }).then(function(res) {
    if (sessionLost(res)) {
      showLoginNotice();
      if (opts.onDone) opts.onDone();
      return;
    }
    if (res.status === 403 || (res.status === 409 && staleAnswer(res))) {
      res.text().then(showPageNotice);
      if (opts.onDone) opts.onDone();
      return;
    }
    var ok = opts.okStatus ? res.status === opts.okStatus : res.ok;
    if (ok) {
      var dlg = opts.dialogId ? document.getElementById(opts.dialogId) : null;
      if (dlg) dlg.close();
      if (opts.onOK) opts.onOK(res);
    } else {
      res.text().then(function(t) {
        if (opts.onErr) { opts.onErr(t); return; }
        if (!flash) return;
        if (!t) {
          if (opts.failMsg) setFlashText(flash, 'err', opts.failMsg);
          else flash.textContent = '';
        } else if (/^text\/html/.test(res.headers.get('Content-Type') || '')) {
          flash.innerHTML = t;
        } else {
          setFlashText(flash, 'err', t);
        }
      });
    }
  });
  p.catch(function() {
    var msg = opts.catchMsg || 'Request failed.';
    if (flash) setFlashText(flash, 'err', msg);
    else if (opts.onErr) opts.onErr(msg);
    else showUnansweredNotice();
  });
}

document.addEventListener('click', function(e) {
  if (!e.target.matches || !e.target.matches('#sidebar-toggle, #sidebar-rail')) return;
  if (window.matchMedia('(max-width: 768px)').matches) {
    const sidebar = document.getElementById('sidebar');
    if (sidebar) sidebar.classList.toggle('open');
    return;
  }
  const layout = document.getElementById('main-layout');
  if (layout) setSidebarCollapsed(!layout.classList.contains('sidebar-collapsed'));
});

function setSidebarCollapsed(collapsed) {
  var layout = document.getElementById('main-layout');
  if (!layout) return;
  layout.classList.toggle('sidebar-collapsed', collapsed);
  document.cookie = document.documentElement.dataset.app + '_sidebar=' + (collapsed ? 'collapsed' : '') +
    '; path=/; max-age=' + (collapsed ? 31536000 : 0);
  // A collapsed layout renders its lazy panels without a load trigger;
  // this event fetches them.
  if (!collapsed) htmx.trigger(document.body, 'sidebar-shown');
}

function revealSidebarFor(el) {
  if (el && el.closest && el.closest('#sidebar')) setSidebarCollapsed(false);
}

// The topbar wraps to several rows at narrow widths, so the drawer's top
// comes from its measured height. Set on the drawer, its one reader: on
// the root it would restyle the whole page.
(function () {
  function sync() {
    var tb = document.getElementById('topbar');
    var drawer = document.getElementById('sidebar');
    if (!tb || !drawer) return;
    drawer.style.setProperty('--topbar-h', Math.round(tb.getBoundingClientRect().height) + 'px');
  }
  document.addEventListener('DOMContentLoaded', sync);
  window.addEventListener('resize', sync);
  window.addEventListener('load', sync);
})();
