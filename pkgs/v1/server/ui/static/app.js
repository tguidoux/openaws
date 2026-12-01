// openaws Web UI JavaScript — shared progressive enhancement; every page
// works without it. Service pages may rely on the helpers exposed here:
// window.copyToClipboard, window.toggleCreateForm, window.toggleFifoHint.
// uiPath prefixes an absolute UI path with the base path the page is served
// under (set by the openaws console proxy, e.g. /services/sqs), so the same
// UI works standalone and embedded in the console.
function uiPath(path) {
    const meta = document.querySelector('meta[name="openaws-base-path"]');
    return (meta ? meta.content : '') + path;
}

(function() {
'use strict';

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

// Confirmation dialogs for destructive forms: <form data-confirm="...">
// Delegated so forms re-rendered by auto-refresh are covered too. A form that
// is going ahead marks its submit button busy so it can't be sent twice.
document.addEventListener('submit', function(e) {
    const form = e.target.closest ? e.target.closest('form') : null;
    if (!form) return;
    if (form.hasAttribute('data-confirm') && !confirm(form.getAttribute('data-confirm'))) {
        e.preventDefault();
        return;
    }
    if (e.defaultPrevented || form.method.toLowerCase() !== 'post') return;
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

// Copy buttons: <button data-copy="element-id">
document.querySelectorAll('[data-copy]').forEach(function(btn) {
    btn.addEventListener('click', function() {
        const el = document.getElementById(btn.getAttribute('data-copy'));
        if (!el || !navigator.clipboard) return;
        navigator.clipboard.writeText(el.textContent).then(function() { copiedFeedback(btn); });
    });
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

// Auto-refresh (services with dynamic tables set the refresh toggle in the layout).
let refreshInterval = 5000;
let refreshTimer = null;
const refreshStates = [
    {label: '2s', ms: 2000},
    {label: '5s', ms: 5000},
    {label: '10s', ms: 10000},
    {label: 'Off', ms: 0},
];
let refreshStateIdx = 1;

function updateRefreshUI() {
    const state = refreshStates[refreshStateIdx];
    const label = document.querySelector('.refresh-label');
    const dot = document.querySelector('.refresh-dot');
    if (label) label.textContent = state.label;
    if (dot) dot.classList.toggle('active', state.ms > 0);
}

function startRefresh() {
    if (refreshTimer) clearInterval(refreshTimer);
    const state = refreshStates[refreshStateIdx];
    if (state.ms === 0) return;
    refreshTimer = setInterval(doRefresh, state.ms);
}

function doRefresh() {
    // Refresh dynamic content when the page registers handler tables.
    // Services provide their own refresh logic by defining
    // window.openawsRefresh; the shared credential and metrics refresh run
    // everywhere.
    if (typeof window.openawsRefresh === 'function') {
        window.openawsRefresh();
    }
    refreshCredentialTable();
    refreshMetricsDashboard();
}

// refreshMetricsDashboard updates the shared metrics page's family tables
// from /api/metrics ([]{Name, Help, Rows:[{Labels, Value}]}).
function refreshMetricsDashboard() {
    const dashboard = document.getElementById('metrics-dashboard');
    if (!dashboard) return;
    fetch(uiPath('/api/metrics'))
        .then(r => { if (!r.ok) throw new Error('HTTP ' + r.status); return r.json(); })
        .then(families => {
            if (!Array.isArray(families)) return;
            families.forEach(fam => {
                const card = dashboard.querySelector('[data-family-name="' + CSS.escape(fam.Name) + '"]');
                if (!card) return;
                const tbody = card.querySelector('tbody');
                if (!tbody) return;
                if (!fam.Rows || fam.Rows.length === 0) {
                    tbody.innerHTML = '<tr><td colspan="2" class="empty-state">No data yet.</td></tr>';
                    return;
                }
                tbody.innerHTML = '';
                fam.Rows.forEach(row => {
                    const tr = document.createElement('tr');
                    const tdLabels = document.createElement('td');
                    tdLabels.className = 'mono small';
                    tdLabels.textContent = row.Labels;
                    const tdValue = document.createElement('td');
                    tdValue.className = 'num';
                    tdValue.textContent = row.Value;
                    tr.appendChild(tdLabels);
                    tr.appendChild(tdValue);
                    tbody.appendChild(tr);
                });
            });
        })
        .catch(() => {});
}

function refreshCredentialTable() {
    const credTable = document.getElementById('credential-table');
    if (credTable && !document.querySelector('.credential-created-card')) {
        fetch(uiPath('/api/credentials'))
            .then(r => { if (!r.ok) throw new Error('HTTP ' + r.status); return r.json(); })
            .then(creds => {
                const tbody = credTable.querySelector('tbody');
                if (!tbody) return;
                if (!creds || creds.length === 0) {
                    tbody.innerHTML = '';
                    return;
                }
                tbody.innerHTML = '';
                creds.forEach(c => {
                    const tr = document.createElement('tr');
                    const encodedID = encodeURIComponent(c.ID);
                    tr.innerHTML = `
                        <td data-label="Label">${escapeHtml(c.Label)}</td>
                        <td data-label="Access Key ID" class="mono">${escapeHtml(c.AccessKeyID)}</td>
                        <td data-label="Region">${escapeHtml(c.Region)}</td>
                        <td data-label="Account ID">${escapeHtml(c.AccountID)}</td>
                        <td data-label="Created">${escapeHtml(c.CreatedAt)}</td>
                        <td data-label="Actions" class="action-cell">
                            <form method="POST" action="${uiPath('/credentials/' + encodedID + '/delete')}" class="inline" data-confirm="Delete credential ${escapeJsString(c.Label)}? This cannot be undone.">
                                <button type="submit" class="btn btn-sm btn-danger">Delete</button>
                            </form>
                        </td>
                    `;
                    const deleteForm = tr.querySelector('form');
                    if (deleteForm) attachConfirmOnSubmit(deleteForm, 'Delete credential ' + c.Label + '? This cannot be undone.');
                    tbody.appendChild(tr);
                });
            })
            .catch(() => {});
    }
}

function attachConfirmOnSubmit(form, message) {
    form.addEventListener('submit', function(e) {
        if (!confirm(message)) {
            e.preventDefault();
        }
    });
}

function escapeHtml(str) {
    if (str == null) return '';
    return String(str)
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

function escapeJsString(str) {
    if (str == null) return '';
    return String(str)
        .replace(/\\/g, '\\\\')
        .replace(/'/g, "\\'")
        .replace(/"/g, '\\"')
        .replace(/\n/g, '\\n')
        .replace(/\r/g, '\\r');
}

document.getElementById('refresh-toggle')?.addEventListener('click', function() {
    refreshStateIdx = (refreshStateIdx + 1) % refreshStates.length;
    updateRefreshUI();
    startRefresh();
});

updateRefreshUI();
// Only pages with something to refresh (credential table, metrics dashboard
// or a service-registered handler) show the toggle and auto-refresh; elsewhere
// the toggle would promise live data that never comes.
const refreshToggle = document.getElementById('refresh-toggle');
if (typeof window.openawsRefresh === 'function' || document.getElementById('credential-table') || document.getElementById('metrics-dashboard')) {
    startRefresh();
} else if (refreshToggle) {
    refreshToggle.hidden = true;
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
document.querySelectorAll('[data-open-create]').forEach(function(a) {
    a.addEventListener('click', function(e) { if (openCreate()) e.preventDefault(); });
});
if (location.hash === '#create') openCreate();
// A create form re-rendered with an error stays open.
document.querySelectorAll('details.oa-create').forEach(function(d) {
    if (d.querySelector('[aria-invalid="true"]')) d.open = true;
});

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
const typeSelect = document.getElementById('type');
const kmsGroup = document.getElementById('kms-group');
if (typeSelect && kmsGroup) {
    const sync = function() { kmsGroup.hidden = typeSelect.value !== 'SecureString'; };
    typeSelect.addEventListener('change', sync);
    sync();
}

})();
