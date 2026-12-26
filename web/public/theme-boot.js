(function () {
  try {
    var root = document.documentElement;
    var safe = false;
    try {
      safe = new URLSearchParams(location.search).get('safe-theme') === '1';
    } catch (e) {}
    var t = localStorage.getItem('starline:theme');
    if (t === 'light' || t === 'dark') {
      root.dataset.theme = t;
      root.classList.toggle('dark', t === 'dark');
    } else if (t === 'system' && window.matchMedia) {
      var sys = window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
      root.dataset.theme = sys;
      root.classList.toggle('dark', sys === 'dark');
    }
    var d = localStorage.getItem('starline:density');
    if (d === 'compact' || d === 'comfortable') {
      root.dataset.density = d;
    }
    var s = safe ? 'solid' : localStorage.getItem('starline:surface');
    if (s === 'glass' || s === 'solid') {
      root.dataset.surface = s;
    }
    var p = safe ? 'obsidian' : localStorage.getItem('starline:preset');
    if (p === 'obsidian' || p === 'arctic' || p === 'graphite') {
      root.dataset.preset = p;
    }
    var a = safe ? 'starlight' : localStorage.getItem('starline:accent');
    if (a === 'starlight' || a === 'teal' || a === 'violet' || a === 'amber') {
      root.dataset.accent = a;
    }
    var l = localStorage.getItem('starline:locale');
    if (l === 'zh-CN' || l === 'en-US') {
      root.lang = l;
    }
  } catch (e) {}
})();
