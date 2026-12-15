// openaws Web UI JavaScript — shared progressive enhancement; every page
// works without it. Service pages may rely on the helpers exposed here:
// window.copyToClipboard, window.toggleCreateForm, window.toggleFifoHint,
// window.openawsRefreshPage and the optional window.openawsRefresh hook
// (see the Refresh control below). Tables with row selection and bulk
// actions (form[data-bulk], see Bulk actions below) are handled here too.
// uiPath prefixes an absolute UI path with the base path the page is served
// under (set by the openaws console proxy, e.g. /services/sqs), so the same
// UI works standalone and embedded in the console.
function uiPath(path) {
    const meta = document.querySelector('meta[name="openaws-base-path"]');
    return (meta ? meta.content : '') + path;
}

(function() {
'use strict';

// JavaScript is available: styles that must differ without it key off this
// class (e.g. the bulk action bar is always shown when it is missing).
document.documentElement.classList.add('oa-js');

// Sidebar collapse (persisted; theme.js applies it before paint).
const SIDEBAR_KEY = 'openaws-sidebar';
function syncSidebarToggles() {
    const collapsed = document.documentElement.classList.contains('oa-side-collapsed');
    document.querySelectorAll('[data-sidebar-toggle]').forEach(function(btn) {
        btn.setAttribute('aria-pressed', collapsed ? 'true' : 'false');
        const label = collapsed ? 'Expand sidebar' : 'Collapse sidebar';
        btn.setAttribute('aria-label', label);
        btn.title = label;
    });
}
document.querySelectorAll('[data-sidebar-toggle]').forEach(function(btn) { btn.addEventListener('click', function() {
    const collapsed = document.documentElement.classList.toggle('oa-side-collapsed');
    try { localStorage.setItem(SIDEBAR_KEY, collapsed ? 'collapsed' : 'expanded'); } catch (e) { /* storage disabled */ }
    syncSidebarToggles();
}); });
syncSidebarToggles();

// Theme toggle (persisted; theme.js applies the saved theme before paint).
// One key for every service so the console and the service UIs it proxies
// (same origin) always share the theme.
const THEME_KEY = 'openaws-theme';
document.querySelectorAll('[data-theme-toggle]').forEach(function(btn) { btn.addEventListener('click', function() {
    const root = document.documentElement;
    const next = root.getAttribute('data-theme') === 'light' ? 'dark' : 'light';
    // Suppress transitions so every color does not animate at once.
    root.classList.add('theme-switching');
    root.setAttribute('data-theme', next);
    window.getComputedStyle(root).opacity;
    requestAnimationFrame(function() {
        requestAnimationFrame(function() { root.classList.remove('theme-switching'); });
    });
    try { localStorage.setItem(THEME_KEY, next); } catch (e) { /* storage disabled */ }
}); });

// Code blocks that scroll (long commands, policies, Terraform) take keyboard
// focus so arrow keys can scroll them (WCAG 2.1.1). Re-run after refresh and
// resize, since a block only scrolls once its content outgrows the viewport.
function focusableScrollers(root) {
    (root || document).querySelectorAll('pre').forEach(function(pre) {
        const scrolls = pre.scrollWidth > pre.clientWidth + 1 || pre.scrollHeight > pre.clientHeight + 1;
        if (scrolls && !pre.hasAttribute('tabindex')) {
            pre.setAttribute('tabindex', '0');
            pre.setAttribute('data-oa-scroller', '');
        } else if (!scrolls && pre.hasAttribute('data-oa-scroller')) {
            pre.removeAttribute('tabindex');
            pre.removeAttribute('data-oa-scroller');
        }
    });
}
focusableScrollers();
window.addEventListener('resize', function() { focusableScrollers(); });
document.addEventListener('openaws:refresh', function(e) { focusableScrollers(e.detail && e.detail.root); });

// ---------------------------------------------------------------------------
// Confirm dialog: an in-app modal <dialog> instead of window.confirm(), so the
// question is styled, keyboard friendly and names the action on its button.
// window.openawsConfirm(message | {message, title, confirmLabel, danger})
// returns a Promise<boolean>. The first sentence of the message is the title
// and the rest its description ("Delete queue x? This cannot be undone.").
// Focus stays in the dialog (modal), Esc or Cancel dismisses it, and focus
// returns to the control that opened it. Destructive questions focus Cancel.
// ---------------------------------------------------------------------------
let confirmEl = null;
function confirmDialog() {
    if (confirmEl) return confirmEl;
    confirmEl = document.createElement('dialog');
    confirmEl.className = 'oa-confirm';
    confirmEl.setAttribute('aria-labelledby', 'oa-confirm-title');
    confirmEl.setAttribute('aria-describedby', 'oa-confirm-desc');
    confirmEl.innerHTML =
        '<form method="dialog" class="oa-confirm-form">' +
        '<h2 id="oa-confirm-title" class="oa-confirm-title"></h2>' +
        '<p id="oa-confirm-desc" class="oa-confirm-desc"></p>' +
        '<div class="oa-confirm-actions">' +
        '<button type="submit" value="cancel" class="btn btn-secondary" data-confirm-cancel>Cancel</button>' +
        '<button type="submit" value="ok" class="btn" data-confirm-ok></button>' +
        '</div></form>';
    // A click on the backdrop (outside the panel) cancels.
    confirmEl.addEventListener('click', function(e) {
        if (e.target === confirmEl) confirmEl.close('cancel');
    });
    // Tab and Shift+Tab cycle between the two buttons: the modal dialog
    // already keeps focus off the page behind, this also keeps it off the
    // browser toolbar.
    confirmEl.addEventListener('keydown', function(e) {
        if (e.key !== 'Tab') return;
        const first = confirmEl.querySelector('[data-confirm-cancel]');
        const last = confirmEl.querySelector('[data-confirm-ok]');
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
    });
    document.body.appendChild(confirmEl);
    return confirmEl;
}
function splitQuestion(text) {
    const m = /^(.+?[?.!])\s+(\S[\s\S]*)$/.exec(text.trim());
    return m ? { title: m[1], desc: m[2] } : { title: text.trim(), desc: '' };
}
function openawsConfirm(opts) {
    if (typeof opts === 'string') opts = { message: opts };
    const d = confirmDialog();
    if (d.open) return Promise.resolve(false);
    const parts = opts.title ? { title: opts.title, desc: opts.message || '' } : splitQuestion(opts.message || 'Are you sure?');
    const danger = opts.danger !== false;
    d.querySelector('.oa-confirm-title').textContent = parts.title;
    const desc = d.querySelector('.oa-confirm-desc');
    desc.textContent = parts.desc;
    desc.hidden = !parts.desc;
    if (parts.desc) d.setAttribute('aria-describedby', 'oa-confirm-desc'); else d.removeAttribute('aria-describedby');
    const ok = d.querySelector('[data-confirm-ok]');
    ok.textContent = opts.confirmLabel || 'Confirm';
    ok.className = 'btn ' + (danger ? 'btn-danger' : 'btn-primary');
    const opener = document.activeElement;
    return new Promise(function(resolve) {
        d.returnValue = '';
        d.addEventListener('close', function done() {
            d.removeEventListener('close', done);
            if (opener && opener.focus && document.contains(opener)) opener.focus({ preventScroll: true });
            resolve(d.returnValue === 'ok');
        });
        d.showModal();
        (danger ? d.querySelector('[data-confirm-cancel]') : ok).focus();
    });
}
window.openawsConfirm = openawsConfirm;

// confirmLabel names the confirm button after the control that asked: the
// submit button's text ("Delete", "Purge") unless data-confirm-label is set.
function confirmLabel(form, btn) {
    const own = (btn && btn.getAttribute('data-confirm-label')) || form.getAttribute('data-confirm-label');
    if (own) return own;
    const text = btn ? (btn.getAttribute('aria-label') || btn.textContent || '').trim() : '';
    return text && text.length <= 24 ? text : 'Confirm';
}
function isDanger(form, btn) {
    if (form.hasAttribute('data-confirm-safe') || (btn && btn.hasAttribute('data-confirm-safe'))) return false;
    return !!((btn && btn.matches('.btn-danger')) || /^\s*(delete|remove|purge|revoke|stop|discard|deregister|terminate)\b/i.test(form.getAttribute('data-confirm') || (btn && btn.getAttribute('data-confirm')) || ''));
}

// Confirmation for destructive forms: <form data-confirm="..."> or a submit
// button with data-confirm (bulk actions). Delegated so forms re-rendered by
// auto-refresh are covered too. Without JavaScript the form submits as is.
// The submit is held, the dialog asks, and a confirmed form is submitted
// again with the same button. A form that is going ahead marks its submit
// button busy so it can't be sent twice.
const confirmed = new WeakSet();
document.addEventListener('submit', function(e) {
    const form = e.target.closest ? e.target.closest('form') : null;
    if (!form || form.method.toLowerCase() === 'dialog') return;
    const submitter = e.submitter || null;
    const message = (submitter && submitter.getAttribute('data-confirm')) || form.getAttribute('data-confirm');
    if (message && !confirmed.has(form)) {
        e.preventDefault();
        e.stopImmediatePropagation();
        openawsConfirm({ message: message, confirmLabel: confirmLabel(form, submitter), danger: isDanger(form, submitter) }).then(function(ok) {
            if (!ok) return;
            confirmed.add(form);
            if (submitter && form.requestSubmit) form.requestSubmit(submitter);
            else if (form.requestSubmit) form.requestSubmit();
            else form.submit();
        });
        return;
    }
    confirmed.delete(form);
    if (e.defaultPrevented || form.method.toLowerCase() !== 'post') return;
    guardSubmitting.add(form);
    const btn = e.submitter || form.querySelector('button[type="submit"], button:not([type])');
    if (!btn || btn.getAttribute('aria-busy') === 'true') {
        if (btn) e.preventDefault();
        return;
    }
    btn.setAttribute('aria-busy', 'true');
    btn.style.minWidth = btn.offsetWidth + 'px';
    // Re-enable if the page is restored from the back-forward cache.
    window.addEventListener('pageshow', function() { btn.removeAttribute('aria-busy'); btn.style.minWidth = ''; }, { once: true });
});

// ---------------------------------------------------------------------------
// Unsaved-edit guard: <form data-dirty-guard> (edit forms, policy and JSON
// textareas). Once a field differs from the value the page was rendered
// with, the form is marked data-oa-unsaved and leaving the page (link,
// reload, tab close) asks the browser's "Leave site?" question. Submitting
// the form, or putting every field back, clears it. Page scripts with their
// own state (the CloudWatch dashboard editor) register a check with
// window.openawsGuardUnsaved(function() { return dirty; }).
// ---------------------------------------------------------------------------
const guardChecks = new Map();
const guardSubmitting = new WeakSet();
// openawsGuardUnsaved(key, isDirty): a page script with its own edit state
// registers a check under a key, so re-running the script replaces the
// previous check instead of piling up.
window.openawsGuardUnsaved = function(key, fn) {
    if (typeof key === 'function') { fn = key; key = 'default'; }
    if (typeof fn !== 'function') guardChecks.delete(key); else guardChecks.set(key, fn);
};
function fieldChanged(el) {
    if (!el.name || el.disabled || el.type === 'hidden' || el.type === 'submit' || el.type === 'button' || el.type === 'file') return false;
    if (el.type === 'checkbox' || el.type === 'radio') return el.checked !== el.defaultChecked;
    if (el.tagName === 'SELECT') {
        return Array.prototype.some.call(el.options, function(o) { return o.selected !== o.defaultSelected; }) &&
            !(el.selectedIndex === 0 && !Array.prototype.some.call(el.options, function(o) { return o.defaultSelected; }));
    }
    return el.value !== el.defaultValue;
}
function syncUnsaved(form) {
    const changed = Array.prototype.some.call(form.elements, fieldChanged);
    form.toggleAttribute('data-oa-unsaved', changed);
}
function onGuardEdit(e) {
    const form = e.target && e.target.form;
    if (form && form.hasAttribute('data-dirty-guard')) syncUnsaved(form);
}
document.addEventListener('input', onGuardEdit);
document.addEventListener('change', onGuardEdit);
document.addEventListener('reset', function(e) {
    if (e.target.matches && e.target.matches('form[data-dirty-guard]')) e.target.removeAttribute('data-oa-unsaved');
});
function hasUnsaved() {
    const forms = document.querySelectorAll('form[data-dirty-guard][data-oa-unsaved]');
    for (let i = 0; i < forms.length; i++) if (!guardSubmitting.has(forms[i])) return true;
    for (const fn of guardChecks.values()) { try { if (fn()) return true; } catch (err) { /* a broken check never blocks */ } }
    return false;
}
window.openawsHasUnsaved = hasUnsaved;
window.addEventListener('beforeunload', function(e) {
    if (!hasUnsaved()) return;
    e.preventDefault();
    e.returnValue = '';
});
// A page restored from the back-forward cache can be edited and left again.
window.addEventListener('pageshow', function(e) {
    if (e.persisted) document.querySelectorAll('form[data-dirty-guard]').forEach(function(f) { guardSubmitting.delete(f); syncUnsaved(f); });
});

// announce reads a short status to screen readers (polite live region).
function announce(text) {
    let region = document.getElementById('oa-live');
    if (!region) {
        region = document.createElement('div');
        region.id = 'oa-live';
        region.className = 'sr-only';
        region.setAttribute('aria-live', 'polite');
        document.body.appendChild(region);
    }
    region.textContent = '';
    setTimeout(function() { region.textContent = text; }, 30);
}
window.openawsAnnounce = announce;

// Copy buttons: <button data-copy="element-id">. Delegated so content
// swapped in by the Refresh control is covered too.
document.addEventListener('click', function(e) {
    const btn = e.target.closest ? e.target.closest('[data-copy]') : null;
    if (!btn) return;
    const el = document.getElementById(btn.getAttribute('data-copy'));
    if (!el || !navigator.clipboard) return;
    navigator.clipboard.writeText(el.textContent).then(function() { copiedFeedback(btn); });
});

// copiedFeedback swaps the button label for "Copied" without changing its
// width, announces it to screen readers, then swaps it back. Exposed on
// window for service scripts (tickets "Copy ARN").
window.copiedFeedback = copiedFeedback;
function copiedFeedback(btn) {
    if (btn.dataset.copying) return;
    btn.dataset.copying = '1';
    const original = btn.textContent;
    btn.style.minWidth = btn.offsetWidth + 'px';
    btn.textContent = 'Copied';
    announce('Copied to clipboard');
    if (window.openawsMotion) window.openawsMotion.pop(btn);
    setTimeout(function() {
        btn.textContent = original;
        btn.style.minWidth = '';
        delete btn.dataset.copying;
    }, 1600);
}

// ---------------------------------------------------------------------------
// Bulk actions: a <form data-bulk> holds a table whose rows have a checkbox
// (data-select-row) and an action bar (data-bulk-bar) with one submit button
// per action. The form works without this script; the script adds select
// all, shift-click ranges, a live count, actions enabled only while rows are
// selected, and it keeps the selection when the page refreshes in place.
// Everything is delegated, so content swapped in by the Refresh control is
// covered too.
// ---------------------------------------------------------------------------
const bulkMemory = new Map(); // data-bulk-name -> Set of selected ids

// bulkForm returns the bulk form a checkbox belongs to: its own form, which
// is the ancestor form or the one its "form" attribute names (rows that
// cannot be nested in the form, see ui.SelectCellForm).
function bulkForm(el) {
    if (!el) return null;
    const f = el.form || (el.closest ? el.closest('form[data-bulk]') : null);
    return f && f.matches('form[data-bulk]') ? f : null;
}

// bulkRows lists the row checkboxes of a bulk form, nested or associated.
function bulkRows(form) {
    const out = [];
    form.querySelectorAll('[data-select-row]').forEach(function(c) { out.push(c); });
    document.querySelectorAll('[data-select-row][form]').forEach(function(c) {
        if (c.form === form && Array.prototype.indexOf.call(out, c) < 0) out.push(c);
    });
    return out;
}

// bulkSelectAll finds the "select all" checkbox of a bulk form: inside it, or
// associated with it by its form attribute.
function bulkSelectAll(form) {
    const inner = form.querySelector('[data-select-all]');
    if (inner) return inner;
    let found = null;
    document.querySelectorAll('[data-select-all][form]').forEach(function(c) { if (c.form === form) found = c; });
    return found;
}

function bulkSync(form) {
    const rows = bulkRows(form);
    const selected = rows.filter(function(c) { return c.checked; });
    const all = bulkSelectAll(form);
    if (all) {
        all.checked = rows.length > 0 && selected.length === rows.length;
        all.indeterminate = selected.length > 0 && selected.length < rows.length;
    }
    // Highlight the row of every selected checkbox: a table row, or the
    // element marked as its row (lists that are not tables).
    rows.forEach(function(c) {
        const row = c.closest('tr, [data-select-row-wrap]');
        if (row) row.classList.toggle('is-selected', c.checked);
    });
    const bar = form.querySelector('[data-bulk-bar]');
    if (!bar) return;
    bar.hidden = selected.length === 0;
    const count = bar.querySelector('[data-bulk-count]');
    if (count) count.textContent = selected.length + ' selected';
    bar.querySelectorAll('button[name="action"]').forEach(function(b) { b.disabled = selected.length === 0; });
    // An action that needs a value (a status) waits for one; an action that
    // accepts the empty value (unassign) only lists the fields it requires.
    bar.querySelectorAll('button[name="action"][data-needs]').forEach(function(btn) {
        const field = bar.querySelector('select[name="' + btn.getAttribute('data-needs') + '"]');
        if (field && selected.length) btn.disabled = field.value === '' && btn.getAttribute('data-needs-empty') !== '1';
    });
    const name = form.getAttribute('data-bulk-name');
    if (name) {
        if (selected.length) bulkMemory.set(name, new Set(selected.map(function(c) { return c.value; })));
        else bulkMemory.delete(name);
    }
}

// bulkRestore re-checks the rows the user had selected before the content
// was swapped in (ids that are gone from the list are dropped).
function bulkRestore(root) {
    root.querySelectorAll('form[data-bulk]').forEach(function(form) {
        const name = form.getAttribute('data-bulk-name');
        const saved = name ? bulkMemory.get(name) : null;
        if (saved) {
            bulkRows(form).forEach(function(c) { c.checked = saved.has(c.value); });
        }
        bulkSync(form);
    });
}

let bulkAnchor = null; // last row checkbox clicked, for shift-click ranges

document.addEventListener('change', function(e) {
    const c = e.target;
    if (!c.matches) return;
    // A value field of the action bar re-evaluates the buttons that need it.
    if (c.matches('select') && c.closest && c.closest('[data-bulk-bar]')) {
        const form = bulkForm(c);
        if (form) bulkSync(form);
        return;
    }
    if (c.hasAttribute('data-select-all')) {
        const form = bulkForm(c);
        if (!form) return;
        bulkRows(form).forEach(function(row) { row.checked = c.checked; });
        bulkAnchor = null;
        bulkSync(form);
        return;
    }
    if (c.hasAttribute('data-select-row')) {
        const form = bulkForm(c);
        if (!form) return;
        // Shift-click selects the range from the last clicked row.
        if (e.shiftKey && bulkAnchor && bulkAnchor.form === c.form) {
            const rows = bulkRows(form);
            const a = rows.indexOf(bulkAnchor), b = rows.indexOf(c);
            if (a >= 0 && b >= 0) {
                for (let i = Math.min(a, b); i <= Math.max(a, b); i++) rows[i].checked = c.checked;
            }
        }
        bulkAnchor = c;
        bulkSync(form);
    }
});

// A click anywhere in a select cell toggles its checkbox (the checkbox itself
// handles its own clicks).
document.addEventListener('click', function(e) {
    const cell = e.target.closest ? e.target.closest('.select-cell') : null;
    if (!cell || e.target.matches('input[type="checkbox"]')) return;
    const c = cell.querySelector('input[type="checkbox"]');
    if (!c) return;
    e.preventDefault();
    c.checked = !c.checked;
    c.dispatchEvent(new Event('change', { bubbles: true }));
});

// A bulk form that is submitted marks the pressed action busy so it cannot
// be sent twice (the shared submit handler only covers the default button).
document.addEventListener('submit', function(e) {
    const form = e.target;
    if (!form.matches || !form.matches('form[data-bulk]')) return;
    const btn = e.submitter || null;
    if (btn && btn.name === 'action') {
        btn.setAttribute('aria-busy', 'true');
        window.addEventListener('pageshow', function() { btn.removeAttribute('aria-busy'); }, { once: true });
    }
});

bulkRestore(document);

// ---------------------------------------------------------------------------
// Refresh control (the layout's "oa-refresh" in the panel header): a Refresh
// button, an auto-refresh interval (Off/5s/10s/30s/1m, remembered per service)
// and a "Last updated" status. A refresh fetches the current URL with the
// X-OpenAWS-Partial header and swaps in the new #main .oa-page content,
// keeping scroll, focus, open <details> and the values of forms being edited.
// A page may instead register window.openawsRefresh (optionally returning a
// Promise) to update its data in place; it can call
// window.openawsRefreshPage() to fall back to the swap. After a swap,
// 'openaws:refresh' is dispatched on document with detail.root (the new
// content) so page scripts can re-bind. Auto-refresh pauses while the tab is
// hidden or the user is editing (typing, a dirty or invalid form, an open
// create form or dialog, a selection or a submit in flight).
// ---------------------------------------------------------------------------
const REFRESH_KEY = 'openaws-refresh:';
const REFRESH_OPTIONS = [0, 5, 10, 30, 60];
const refreshCtl = document.querySelector('[data-oa-refresh]');

function pageRoot() { return document.querySelector('#main .oa-page'); }

// POST forms the user typed into are "dirty" until they are submitted or
// the page is left (GET filter forms only pause while focused).
document.addEventListener('input', markDirty);
document.addEventListener('change', markDirty);
function markDirty(e) {
    const form = e.target && e.target.form;
    const root = pageRoot();
    if (form && root && root.contains(form) && form.method.toLowerCase() === 'post' &&
        !e.target.matches('[data-autosubmit], [data-autosubmit-change]')) {
        form.setAttribute('data-oa-dirty', '');
    }
}
// Create forms the user opened (not the ones open by default on an empty list).
document.addEventListener('toggle', function(e) {
    const d = e.target;
    if (!d.matches || !d.matches('details.oa-create')) return;
    if (d.open) d.setAttribute('data-oa-opened', ''); else d.removeAttribute('data-oa-opened');
}, true);

// isEditing reports why auto-refresh should wait ('' when it may run).
function isEditing() {
    const root = pageRoot();
    if (!root) return 'no content';
    const a = document.activeElement;
    if (a && root.contains(a) && (a.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName))) return 'typing';
    if (root.querySelector('form[data-oa-dirty], details.oa-create[open][data-oa-opened], dialog[open], [aria-busy="true"]')) return 'editing';
    if (document.querySelector('dialog.oa-confirm[open]') || hasUnsaved()) return 'editing';
    if (root.querySelector('form[data-bulk] [data-select-row]:checked')) return 'selecting rows';
    const sel = window.getSelection ? window.getSelection() : null;
    if (sel && !sel.isCollapsed && sel.anchorNode && root.contains(sel.anchorNode)) return 'selecting';
    return '';
}

// nodePath / fromPath locate an element in the old and new content by its
// child indexes (the same template renders the same structure).
function nodePath(root, el) {
    const path = [];
    while (el && el !== root) {
        const parent = el.parentElement;
        if (!parent) return null;
        path.unshift(Array.prototype.indexOf.call(parent.children, el));
        el = parent;
    }
    return el === root ? path : null;
}
function fromPath(root, path, tag) {
    let el = root;
    for (let i = 0; path && el && i < path.length; i++) el = el.children[path[i]];
    return el && el !== root && (!tag || el.tagName === tag) ? el : null;
}
function detailsKey(d, i) {
    const s = d.querySelector(':scope > summary');
    return d.id ? '#' + d.id : (s ? s.textContent.trim() : '') + '|' + i;
}
function fieldKeys(root) {
    const out = [];
    root.querySelectorAll('form').forEach(function(form, fi) {
        const seen = {};
        Array.prototype.forEach.call(form.elements, function(el) {
            if (!el.name || el.type === 'hidden' || el.type === 'submit' || el.type === 'button') return;
            const n = seen[el.name] = (seen[el.name] || 0) + 1;
            out.push({ key: fi + ':' + el.name + ':' + n, el: el, dirty: form.hasAttribute('data-oa-dirty') });
        });
    });
    return out;
}

function captureState(root) {
    const st = { x: window.scrollX, y: window.scrollY, details: {}, fields: {}, scrolls: [], focus: null };
    root.querySelectorAll('details').forEach(function(d, i) { st.details[detailsKey(d, i)] = { open: d.open, opened: d.hasAttribute('data-oa-opened') }; });
    fieldKeys(root).forEach(function(f) {
        if (f.dirty) st.fields[f.key] = (f.el.type === 'checkbox' || f.el.type === 'radio') ? { checked: f.el.checked } : { value: f.el.value };
    });
    root.querySelectorAll('.table-wrap, pre, [data-scroll-keep]').forEach(function(el) {
        if (el.scrollTop || el.scrollLeft) st.scrolls.push({ path: nodePath(root, el), top: el.scrollTop, left: el.scrollLeft });
    });
    const a = document.activeElement;
    if (a && a !== root && root.contains(a)) {
        st.focus = { id: a.id, path: nodePath(root, a), tag: a.tagName };
        try { st.focus.start = a.selectionStart; st.focus.end = a.selectionEnd; } catch (e) { /* not a text field */ }
    }
    return st;
}

function restoreState(root, st) {
    root.querySelectorAll('details').forEach(function(d, i) {
        const k = detailsKey(d, i);
        if (!(k in st.details)) return;
        d.open = st.details[k].open;
        if (st.details[k].opened) d.setAttribute('data-oa-opened', '');
    });
    fieldKeys(root).forEach(function(f) {
        const v = st.fields[f.key];
        if (!v) return;
        if ('checked' in v) f.el.checked = v.checked; else f.el.value = v.value;
        if (f.el.form) f.el.form.setAttribute('data-oa-dirty', '');
    });
    st.scrolls.forEach(function(s) {
        const el = fromPath(root, s.path);
        if (el) { el.scrollTop = s.top; el.scrollLeft = s.left; }
    });
    if (st.focus) {
        const el = (st.focus.id && document.getElementById(st.focus.id)) || fromPath(root, st.focus.path, st.focus.tag);
        if (el && root.contains(el)) {
            el.focus({ preventScroll: true });
            if (st.focus.start != null) { try { el.setSelectionRange(st.focus.start, st.focus.end); } catch (e) { /* not a text field */ } }
        }
    }
    window.scrollTo(st.x, st.y);
}

// runScripts executes the inline scripts of swapped-in content (innerHTML
// does not); scripts with a src are already loaded by the page.
function runScripts(root) {
    root.querySelectorAll('script').forEach(function(old) {
        if (old.src) return;
        const s = document.createElement('script');
        s.textContent = old.textContent;
        old.replaceWith(s);
    });
}

// hoistStylesheets moves the page's stylesheets (e.g. a service's own CSS
// linked from its content) to <head> and drops them from the new content, so
// a swap never unloads and reloads them (no unstyled flash).
function hoistStylesheets(root, fresh) {
    root.querySelectorAll('link[rel="stylesheet"]').forEach(function(l) { document.head.appendChild(l); });
    fresh.querySelectorAll('link[rel="stylesheet"]').forEach(function(l) {
        const href = l.getAttribute('href');
        if (Array.prototype.some.call(document.head.querySelectorAll('link[rel="stylesheet"]'), function(h) { return h.getAttribute('href') === href; })) l.remove();
    });
}

function SessionExpired() { this.message = 'session expired'; }
// A page hook signals an expired session by rejecting with {status: 401}.
function isExpired(err) { return err instanceof SessionExpired || (err != null && err.status === 401); }

// swapPage re-renders the page in place from the server.
function swapPage() {
    return fetch(location.href, {
        headers: { 'X-OpenAWS-Partial': '1', 'Accept': 'text/html' },
        credentials: 'same-origin',
        cache: 'no-store',
    }).then(function(r) {
        if (r.status === 401 || (r.redirected && /\/login$/.test(new URL(r.url).pathname))) throw new SessionExpired();
        if (!r.ok) throw new Error('HTTP ' + r.status);
        return r.text();
    }).then(function(html) {
        const doc = new DOMParser().parseFromString(html, 'text/html');
        const fresh = doc.querySelector('#main .oa-page');
        if (!fresh) throw doc.querySelector('form[action$="/login"]') ? new SessionExpired() : new Error('unexpected page');
        const root = pageRoot();
        if (!root) throw new Error('no content');
        hoistStylesheets(root, fresh);
        const st = captureState(root);
        window.openawsRefresh = undefined;
        root.innerHTML = fresh.innerHTML;
        runScripts(root);
        restoreState(root, st);
        if (window.openawsMotion) window.openawsMotion.initFluid(root);
        // A live page (e.g. a deployment in progress) may stop asking for refresh.
        const ctl = doc.querySelector('[data-oa-refresh]');
        if (ctl && refreshCtl) refreshCtl.setAttribute('data-page', ctl.getAttribute('data-page') || '0');
        document.dispatchEvent(new CustomEvent('openaws:refresh', { detail: { root: root } }));
    });
}

// refreshPage runs one refresh: the page's in-place hook when it has one,
// else the swap. It never overlaps another refresh.
let refreshing = null;
function refreshPage() {
    if (refreshing) return refreshing;
    let p;
    try {
        p = Promise.resolve(typeof window.openawsRefresh === 'function' ? window.openawsRefresh() : swapPage());
    } catch (e) {
        p = Promise.reject(e);
    }
    refreshing = p.finally(function() { refreshing = null; });
    return refreshing;
}
window.openawsRefreshPage = swapPage;

if (refreshCtl && !document.querySelector('#main .credential-created-card')) {
    // Pages showing a one-time secret keep no control: a refresh would drop it.
    refreshCtl.hidden = false;
    const btn = refreshCtl.querySelector('[data-refresh-now]');
    const select = refreshCtl.querySelector('[data-refresh-interval]');
    const dot = refreshCtl.querySelector('[data-refresh-dot]');
    const status = refreshCtl.querySelector('[data-refresh-status]');
    const storeKey = REFRESH_KEY + (refreshCtl.getAttribute('data-service') || location.pathname);
    let lastUpdated = new Date();
    let timer = null;
    let expired = false;

    const snap = function(sec) {
        sec = parseInt(sec, 10) || 0;
        if (sec <= 0) return 0;
        return REFRESH_OPTIONS.slice(1).reduce(function(best, o) { return Math.abs(o - sec) < Math.abs(best - sec) ? o : best; }, 5);
    };
    const stored = function() {
        try { return localStorage.getItem(storeKey); } catch (e) { return null; }
    };
    // The user's choice wins, else the page's live interval, else the service default.
    const interval = function() {
        const s = stored();
        if (s !== null) return snap(s);
        return snap(refreshCtl.getAttribute('data-page')) || snap(refreshCtl.getAttribute('data-default'));
    };
    const relative = function() {
        const s = Math.round((Date.now() - lastUpdated.getTime()) / 1000);
        if (s < 5) return 'just now';
        if (s < 60) return s + ' seconds ago';
        const m = Math.round(s / 60);
        return m === 1 ? '1 minute ago' : m + ' minutes ago';
    };
    const setStatus = function(content, announce) {
        // Auto-refresh successes update silently; manual refreshes and errors are announced.
        status.setAttribute('aria-live', announce ? 'polite' : 'off');
        status.replaceChildren(content);
        if (!announce) setTimeout(function() { status.setAttribute('aria-live', 'polite'); }, 50);
    };
    const showUpdated = function(announce) {
        status.classList.remove('is-error');
        const t = document.createElement('span');
        t.textContent = 'Last updated ' + lastUpdated.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false });
        setStatus(t, announce);
    };
    const showError = function(err) {
        status.classList.add('is-error');
        if (isExpired(err)) {
            const a = document.createElement('a');
            a.href = location.href;
            a.textContent = 'Session expired: sign in';
            setStatus(a, true);
            return;
        }
        const retry = document.createElement('button');
        retry.type = 'button';
        retry.className = 'oa-refresh-retry';
        retry.textContent = 'Refresh failed: retry';
        retry.addEventListener('click', function() { run(true); });
        setStatus(retry, true);
    };
    const syncUI = function() {
        const sec = interval();
        select.value = String(sec);
        dot.classList.toggle('active', sec > 0 && !expired);
        refreshCtl.classList.toggle('is-auto', sec > 0);
    };
    const schedule = function() {
        clearTimeout(timer);
        timer = null;
        const sec = interval();
        if (sec > 0 && !expired) timer = setTimeout(tick, sec * 1000);
    };
    function run(manual) {
        btn.setAttribute('aria-busy', 'true');
        refreshCtl.classList.add('is-loading');
        return refreshPage().then(function() {
            lastUpdated = new Date();
            showUpdated(manual);
        }, function(err) {
            if (isExpired(err)) expired = true;
            showError(err);
        }).finally(function() {
            btn.removeAttribute('aria-busy');
            refreshCtl.classList.remove('is-loading');
            syncUI();
            schedule();
        });
    }
    function tick() {
        const why = document.hidden ? 'hidden' : isEditing();
        refreshCtl.classList.toggle('is-paused', !!why);
        dot.title = why ? 'Auto-refresh paused while you are ' + (why === 'hidden' ? 'away' : why) : '';
        if (why) { schedule(); return; }
        run(false);
    }

    btn.addEventListener('click', function() { expired = false; run(true); });
    select.addEventListener('change', function() {
        try { localStorage.setItem(storeKey, select.value); } catch (e) { /* storage disabled */ }
        expired = false;
        syncUI();
        schedule();
    });
    status.addEventListener('pointerenter', function() { status.title = 'Updated ' + relative(); });
    status.addEventListener('focusin', function() { status.title = 'Updated ' + relative(); });
    // Coming back to the tab refreshes at once when an update is overdue.
    document.addEventListener('visibilitychange', function() {
        if (document.hidden || expired) return;
        const sec = interval();
        if (sec > 0 && Date.now() - lastUpdated.getTime() >= sec * 1000) tick();
    });
    // Another tab of the same service changed the interval.
    window.addEventListener('storage', function(e) {
        if (e.key === storeKey) { syncUI(); schedule(); }
    });
    showUpdated(false);
    syncUI();
    schedule();
}

// Create forms collapsed in <details class="oa-create" id="create">: the
// header "Create …" button (and a #create link) opens the form and focuses
// its first field. Without JavaScript the #create anchor still scrolls to it.
function openCreate() {
    const d = document.getElementById('create');
    if (!d || d.tagName !== 'DETAILS') return false;
    d.open = true;
    d.scrollIntoView({ block: 'start', behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    const field = d.querySelector('input:not([type="hidden"]), select, textarea');
    if (field) field.focus({ preventScroll: true });
    return true;
}
document.addEventListener('click', function(e) {
    const a = e.target.closest ? e.target.closest('[data-open-create]') : null;
    if (a && openCreate()) e.preventDefault();
});
if (location.hash === '#create') openCreate();
// A create form re-rendered with an error stays open.
function openInvalidCreateForms(root) {
    root.querySelectorAll('details.oa-create').forEach(function(d) {
        if (d.querySelector('[aria-invalid="true"]')) d.open = true;
    });
}
openInvalidCreateForms(document);

// --- Global helpers for inline onclick handlers ---

// copyToClipboard copies text from an element and shows feedback on the button.
window.copyToClipboard = function(elementId, btn) {
    const text = document.getElementById(elementId).textContent;
    navigator.clipboard.writeText(text).then(function() { copiedFeedback(btn); });
};

// toggleCreateForm shows/hides the create credential form.
window.toggleCreateForm = function() {
    const form = document.getElementById('create-form');
    if (form) form.style.display = form.style.display === 'none' ? 'block' : 'none';
};

// toggleFifoHint updates the queue name placeholder based on FIFO checkbox state.
window.toggleFifoHint = function() {
    const nameInput = document.getElementById('queueName');
    const isFifo = document.getElementById('fifoQueue').checked;
    if (isFifo && !nameInput.value.endsWith('.fifo')) {
        nameInput.placeholder = 'my-queue.fifo (must end with .fifo)';
    } else {
        nameInput.placeholder = 'my-queue or my-queue.fifo';
    }
};

// Show the KMS key picker only for SecureString parameters (SSM).
function syncKmsGroup() {
    const typeSelect = document.getElementById('type');
    const kmsGroup = document.getElementById('kms-group');
    if (typeSelect && kmsGroup) kmsGroup.hidden = typeSelect.value !== 'SecureString';
}
document.addEventListener('change', function(e) { if (e.target.id === 'type') syncKmsGroup(); });
syncKmsGroup();

// Content swapped in by the Refresh control: re-run the per-page setup.
document.addEventListener('openaws:refresh', function(e) {
    openInvalidCreateForms(e.detail.root);
    bulkRestore(e.detail.root);
    syncKmsGroup();
});

})();
