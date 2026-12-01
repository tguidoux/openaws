// Applies the saved theme (else the system preference) before first paint,
// so the page never flashes the wrong theme.
// One key for every service so the console and the service UIs it proxies
// (same origin) share the theme.
(function() {
    try {
        var t = localStorage.getItem('openaws-theme');
        if (t !== 'light' && t !== 'dark') {
            t = window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
        }
        document.documentElement.setAttribute('data-theme', t);
        // The sidebar remembers whether it was collapsed to an icon rail.
        if (localStorage.getItem('openaws-sidebar') === 'collapsed') document.documentElement.classList.add('oa-side-collapsed');
    } catch (e) { /* storage disabled */ }
})();
