// openaws console motion layer (GSAP). Progressive enhancement: every page
// works without it.
//
// Follows the Vibe-Cyber motion system: motion explains change only.
// - durations from the tokens (140ms fades, 200ms enter, 260ms panels);
//   start fast, land soft; exits shorter and smaller, never bouncing;
// - one hover highlight per list ([data-fluid]) that glides from row to row
//   instead of blinking, fades in fresh where the pointer enters and goes
//   out over empty space;
// - transform and opacity only, no overshoot; under reduced motion travel
//   snaps and only the short fades stay;
// - pages appear without an entrance: a console screen should already be there.
(function() {
'use strict';

const gsap = window.gsap;
const reduce = window.matchMedia('(prefers-reduced-motion: reduce)');
// Duration tokens (Vibe-Cyber): 140ms hover/fade, 200ms quick enter,
// 260ms standard panels; exits shorter and smaller than entrances.
const SPEED = {
    fast: 0.14, fastExit: 0.1,
    moderate: 0.2, moderateExit: 0.14,
    slow: 0.26, slowExit: 0.16,
};
// ease-out-soft, cubic-bezier(0.22, 1, 0.36, 1): fast start, long gentle landing.
const EASE_SOFT = 'power3.out';

function travel(d) { return reduce.matches ? 0 : d; }

// ---------------------------------------------------------------------------
// Fluid hover: one highlight per [data-fluid] list.
// ---------------------------------------------------------------------------
const ITEM = 'a, button, [data-fluid-item]';

function fluidList(list) {
    if (list.dataset.fluidReady) return;
    list.dataset.fluidReady = '1';
    const hl = document.createElement('span');
    hl.className = 'oa-hl';
    hl.setAttribute('aria-hidden', 'true');
    list.prepend(hl);
    let current = null;
    let visible = false;

    function itemFrom(target) {
        const el = target.closest(ITEM);
        return el && el !== list && list.contains(el) && el.parentElement === list ? el : null;
    }

    function place(el, animate) {
        const props = { x: el.offsetLeft, y: el.offsetTop, width: el.offsetWidth, height: el.offsetHeight };
        if (!gsap) { Object.assign(hl.style, { transform: 'translate(' + props.x + 'px,' + props.y + 'px)', width: props.width + 'px', height: props.height + 'px', opacity: 1 }); return; }
        if (animate) {
            // Size snaps (rows share a height); only position travels.
            gsap.set(hl, { width: props.width, height: props.height });
            gsap.to(hl, { x: props.x, y: props.y, duration: travel(SPEED.fast), ease: EASE_SOFT, overwrite: 'auto' });
        } else {
            gsap.set(hl, props);
        }
    }

    function show(el) {
        if (el === current) return;
        // A selected row takes no part in hover: the highlight goes out there.
        if (el.classList.contains('active') || el.getAttribute('aria-selected') === 'true') { hide(); return; }
        const fresh = !visible;
        current = el;
        place(el, !fresh);
        visible = true;
        if (gsap) gsap.to(hl, { opacity: 1, duration: SPEED.fast, ease: 'none', overwrite: fresh ? 'auto' : false });
        else hl.style.opacity = 1;
    }

    function hide() {
        if (!visible) return;
        visible = false;
        current = null;
        if (gsap) gsap.to(hl, { opacity: 0, duration: SPEED.fastExit, ease: 'none' });
        else hl.style.opacity = 0;
    }

    list.addEventListener('pointermove', function(e) {
        if (e.pointerType === 'touch') return;
        const el = itemFrom(e.target);
        if (el) show(el); else hide();
    });
    list.addEventListener('pointerenter', function() { hl.style.willChange = 'transform, opacity'; });
    list.addEventListener('pointerleave', function() { hl.style.willChange = ''; hide(); });
    list.addEventListener('focusin', function(e) {
        const el = itemFrom(e.target);
        if (el && e.target.matches(':focus-visible')) show(el);
    });
    list.addEventListener('focusout', function(e) {
        if (!list.contains(e.relatedTarget)) hide();
    });
    list._fluidHide = hide;
}

function initFluid(root) {
    (root || document).querySelectorAll('[data-fluid]').forEach(fluidList);
}

// ---------------------------------------------------------------------------
// Menus: <details data-menu> opens with a spring, closes with a quick tween,
// closes on outside click and Escape, one open at a time.
// ---------------------------------------------------------------------------
function initMenus() {
    const menus = Array.from(document.querySelectorAll('details[data-menu]'));
    menus.forEach(function(menu) {
        const summary = menu.querySelector('summary');
        const panel = menu.querySelector('.oa-menu-panel');
        menu._wantOpen = menu.open;
        summary.setAttribute('aria-expanded', menu.open ? 'true' : 'false');
        summary.addEventListener('click', function(e) {
            e.preventDefault();
            // The intended state flips at once, so a click during the exit
            // reverses it from where it is.
            if (menu._wantOpen) close(menu); else open(menu);
        });
        menu.addEventListener('keydown', function(e) {
            if (e.key === 'Escape' && menu._wantOpen) {
                e.stopPropagation();
                close(menu);
                summary.focus();
            }
        });
        function open(m) {
            menus.forEach(function(other) { if (other !== m && other._wantOpen) close(other); });
            const reversing = m.open;
            m._wantOpen = true;
            m.open = true;
            summary.setAttribute('aria-expanded', 'true');
            initFluid(panel);
            if (!gsap) return;
            if (reversing) {
                gsap.to(panel, { opacity: 1, y: 0, scale: 1, duration: SPEED.slow, ease: EASE_SOFT, overwrite: true });
            } else {
                gsap.fromTo(panel,
                    { opacity: 0, y: travel(-4), scale: reduce.matches ? 1 : 0.98 },
                    { opacity: 1, y: 0, scale: 1, duration: SPEED.slow, ease: EASE_SOFT, overwrite: true });
            }
        }
        menu._close = close;
    });
    function close(m) {
        const summary = m.querySelector('summary');
        const panel = m.querySelector('.oa-menu-panel');
        m._wantOpen = false;
        summary.setAttribute('aria-expanded', 'false');
        if (!gsap) { m.open = false; return; }
        gsap.to(panel, {
            opacity: 0, y: travel(-4), duration: SPEED.slowExit, ease: 'power1.out', overwrite: true,
            onComplete: function() {
                if (m._wantOpen) return;
                m.open = false;
                gsap.set(panel, { clearProps: 'opacity,transform' });
            },
        });
    }
    document.addEventListener('click', function(e) {
        menus.forEach(function(m) { if (m._wantOpen && !m.contains(e.target)) close(m); });
    });
}

// ---------------------------------------------------------------------------
// Command palette: "/" or Ctrl/Cmd+K searches every service and page in the
// top bar and side navigation ([data-cmd] links).
// ---------------------------------------------------------------------------
function initCommandPalette() {
    const dialog = document.querySelector('[data-cmd-dialog]');
    const triggers = document.querySelectorAll('[data-cmd-open]');
    if (!dialog) return;
    const panel = dialog.querySelector('.oa-cmd-panel');
    const scrim = dialog.querySelector('.oa-cmd-scrim');
    const input = dialog.querySelector('input');
    const listEl = dialog.querySelector('.oa-cmd-list');
    const empty = dialog.querySelector('.oa-cmd-empty');
    let entries = [];
    let results = [];
    let selected = 0;
    let lastFocus = null;

    function collect() {
        const seen = new Set();
        entries = [];
        document.querySelectorAll('a[data-cmd]').forEach(function(a) {
            const href = a.getAttribute('href');
            const key = a.dataset.cmdGroup + '|' + a.dataset.cmd;
            if (!href || seen.has(key)) return;
            seen.add(key);
            entries.push({ title: a.dataset.cmd, group: a.dataset.cmdGroup || '', hint: a.dataset.cmdHint || '', href: href, glyph: a.querySelector('.oa-glyph') });
        });
    }
    if (!document.querySelector('a[data-cmd]')) return;
    triggers.forEach(function(t) { t.hidden = false; });

    function render() {
        const q = input.value.trim().toLowerCase();
        results = entries.filter(function(e) {
            return !q || (e.title + ' ' + e.group + ' ' + e.hint).toLowerCase().includes(q);
        });
        listEl.innerHTML = '';
        let group = null;
        results.forEach(function(e, i) {
            if (e.group !== group) {
                group = e.group;
                const h = document.createElement('div');
                h.className = 'oa-cmd-group';
                h.textContent = group;
                h.setAttribute('role', 'presentation');
                listEl.appendChild(h);
            }
            const a = document.createElement('a');
            a.className = 'oa-cmd-item';
            a.href = e.href;
            a.id = 'oa-cmd-' + i;
            a.setAttribute('role', 'option');
            a.dataset.index = i;
            if (e.glyph) a.appendChild(e.glyph.cloneNode(true));
            const t = document.createElement('span');
            t.className = 'oa-menu-title';
            t.textContent = e.title;
            a.appendChild(t);
            if (e.hint) {
                const d = document.createElement('span');
                d.className = 'oa-menu-desc';
                d.textContent = e.hint;
                a.appendChild(d);
            }
            listEl.appendChild(a);
        });
        empty.hidden = results.length > 0;
        const status = dialog.querySelector('[data-cmd-status]');
        if (status) status.textContent = results.length ? results.length + (results.length === 1 ? ' result' : ' results') : 'No results';
        select(0);
    }

    function select(i) {
        selected = Math.max(0, Math.min(i, results.length - 1));
        listEl.querySelectorAll('.oa-cmd-item').forEach(function(a) {
            const on = Number(a.dataset.index) === selected;
            a.setAttribute('aria-selected', on ? 'true' : 'false');
            if (on) {
                input.setAttribute('aria-activedescendant', a.id);
                a.scrollIntoView({ block: 'nearest' });
            }
        });
    }

    let wantOpen = false;

    function open() {
        if (wantOpen) return;
        const reversing = !dialog.hidden;
        wantOpen = true;
        if (!reversing) lastFocus = document.activeElement;
        collect();
        dialog.hidden = false;
        if (!reversing) input.value = '';
        render();
        input.focus();
        document.documentElement.style.overflow = 'hidden';
        if (gsap && reversing) {
            gsap.to(scrim, { opacity: 1, duration: SPEED.moderate, ease: 'none', overwrite: true });
            gsap.to(panel, { opacity: 1, y: 0, scale: 1, duration: SPEED.slow, ease: EASE_SOFT, overwrite: true });
        } else if (gsap) {
            gsap.fromTo(scrim, { opacity: 0 }, { opacity: 1, duration: SPEED.moderate, ease: 'none' });
            gsap.fromTo(panel, { opacity: 0, y: travel(-8), scale: reduce.matches ? 1 : 0.98 },
                { opacity: 1, y: 0, scale: 1, duration: SPEED.slow, ease: EASE_SOFT });
        }
    }

    function close() {
        if (!wantOpen) return;
        wantOpen = false;
        document.documentElement.style.overflow = '';
        if (lastFocus) lastFocus.focus();
        const done = function() { if (!wantOpen) dialog.hidden = true; };
        if (!gsap) { done(); return; }
        gsap.to(scrim, { opacity: 0, duration: SPEED.slowExit, ease: 'none', overwrite: true });
        gsap.to(panel, { opacity: 0, y: travel(-4), duration: SPEED.slowExit, ease: 'power1.out', overwrite: true, onComplete: done });
    }

    triggers.forEach(function(t) { t.addEventListener('click', open); });
    dialog.querySelectorAll('[data-cmd-close]').forEach(function(el) { el.addEventListener('click', close); });
    input.addEventListener('input', render);
    listEl.addEventListener('pointermove', function(e) {
        const a = e.target.closest('.oa-cmd-item');
        if (a && Number(a.dataset.index) !== selected) select(Number(a.dataset.index));
    });
    dialog.addEventListener('keydown', function(e) {
        if (e.key === 'Escape') { e.preventDefault(); close(); }
        else if (e.key === 'ArrowDown') { e.preventDefault(); select(selected + 1); }
        else if (e.key === 'ArrowUp') { e.preventDefault(); select(selected - 1); }
        else if (e.key === 'Enter') {
            const r = results[selected];
            if (r) { e.preventDefault(); window.location.href = r.href; }
        } else if (e.key === 'Tab') { e.preventDefault(); input.focus(); }
    });
    document.addEventListener('keydown', function(e) {
        const typing = e.target.closest && e.target.closest('input, textarea, select, [contenteditable="true"]');
        if ((e.key === 'k' && (e.metaKey || e.ctrlKey)) || (e.key === '/' && !typing && !e.metaKey && !e.ctrlKey && !e.altKey)) {
            e.preventDefault();
            open();
        }
    });
}

// pop briefly scales an element (copy confirmation).
function pop(el) {
    if (!gsap || reduce.matches) return;
    gsap.fromTo(el, { scale: 0.97 }, { scale: 1, duration: SPEED.fast, ease: EASE_SOFT, clearProps: 'transform' });
}

window.openawsMotion = { initFluid: initFluid, pop: pop, speed: SPEED };

initFluid(document);
initMenus();
initCommandPalette();
})();
