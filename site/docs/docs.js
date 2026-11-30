// Project OWN docs: light and dark, copy buttons, the current page in the
// menu, the menu on phones, and where you are in the page.
(function () {
  var root = document.documentElement;

  // Light and dark: follow the device until you choose. The choice is the
  // same one the home page and the panel remember ("own-theme").
  var theme = document.getElementById('theme');
  if (theme) theme.addEventListener('click', function () {
    var set = root.getAttribute('data-theme');
    var dark = set ? set === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches;
    var next = dark ? 'light' : 'dark';
    root.setAttribute('data-theme', next);
    try { localStorage.setItem('own-theme', next); } catch (e) {}
  });

  // The current page, marked in the list of pages.
  var page = function (href) {
    var p = href.split('#')[0].split('?')[0].replace(/\/+$/, '/');
    var name = p.slice(p.lastIndexOf('/') + 1);
    if (name === '' || name === '.') name = 'index';
    return name.replace(/\.html$/, '');
  };
  var here = page(location.pathname);
  var side = document.getElementById('side');
  if (side) side.querySelectorAll('nav a').forEach(function (a) {
    if (page(a.getAttribute('href')) === here) a.setAttribute('aria-current', 'page');
  });

  // Copy buttons on every command and code block.
  function copy(text, btn, label) {
    var done = function (msg) {
      btn.textContent = msg; btn.classList.add('done');
      setTimeout(function () { btn.textContent = label; btn.classList.remove('done'); }, 1800);
    };
    var fallback = function () {
      // Older browsers, or a page opened over plain http: select it instead.
      var box = btn.parentNode.querySelector('code') || btn.parentNode;
      var r = document.createRange(); r.selectNodeContents(box);
      var s = getSelection(); s.removeAllRanges(); s.addRange(r);
      var ok = false;
      try { ok = document.execCommand('copy'); } catch (e) {}
      done(ok ? 'Copied' : 'Ctrl+C');
    };
    if (navigator.clipboard && window.isSecureContext) navigator.clipboard.writeText(text).then(function () { done('Copied'); }, fallback);
    else fallback();
  }
  document.querySelectorAll('.cmd, .code').forEach(function (box) {
    var code = box.querySelector('code');
    if (!code) return;
    var btn = document.createElement('button');
    btn.type = 'button'; btn.className = 'copy'; btn.textContent = 'Copy';
    btn.setAttribute('aria-label', box.classList.contains('cmd') ? 'Copy the command' : 'Copy this ' + (box.getAttribute('data-lang') || 'code'));
    btn.addEventListener('click', function () { copy(code.textContent.replace(/\n$/, ''), btn, 'Copy'); });
    box.appendChild(btn);
  });

  // A link on each heading, for sharing a section.
  document.querySelectorAll('article h2[id], article h3[id]').forEach(function (h) {
    var a = document.createElement('a');
    a.className = 'hash'; a.href = '#' + h.id; a.textContent = '#';
    a.setAttribute('aria-label', 'Link to this section');
    h.appendChild(a);
  });

  // The menu on phones: the list of pages, under the bar.
  var btn = document.getElementById('menu');
  if (btn && side) {
    var open = function (on, focus) {
      root.classList.toggle('menu-open', on);
      btn.setAttribute('aria-expanded', on ? 'true' : 'false');
      if (on) {
        var cur = side.querySelector('[aria-current="page"]') || side.querySelector('a');
        if (cur && focus) cur.focus();
      } else if (focus) btn.focus();
    };
    btn.addEventListener('click', function () { open(!root.classList.contains('menu-open'), true); });
    side.addEventListener('click', function (e) { if (e.target.closest('a')) open(false, false); });
    addEventListener('keydown', function (e) { if (e.key === 'Escape' && root.classList.contains('menu-open')) open(false, true); });
    matchMedia('(min-width: 901px)').addEventListener('change', function (m) { if (m.matches) open(false, false); });
  }

  // "On this page": the section you're reading, marked as you scroll.
  var links = Array.prototype.slice.call(document.querySelectorAll('.toc a'));
  if (links.length) {
    var heads = links.map(function (a) { return document.getElementById(a.getAttribute('href').slice(1)); });
    var ticking = false;
    var mark = function () {
      ticking = false;
      var at = 0;
      for (var i = 0; i < heads.length; i++) if (heads[i] && heads[i].getBoundingClientRect().top < Math.max(140, innerHeight * .3)) at = i;
      if (innerHeight + scrollY >= document.documentElement.scrollHeight - 4) at = heads.length - 1;
      links.forEach(function (a, i) { a.classList.toggle('on', i === at); });
    };
    addEventListener('scroll', function () { if (!ticking) { ticking = true; requestAnimationFrame(mark); } }, { passive: true });
    mark();
  }
})();
