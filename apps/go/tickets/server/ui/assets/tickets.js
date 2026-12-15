// OpenTickets UI enhancements: keyboard shortcuts, dialogs, auto-submitting
// property pickers and board drag & drop. Every page works without it.
(function () {
    'use strict';

    // Dialogs: <button data-open-dialog="id" [data-state-type="..."]>.
    function openDialog(id, opts) {
        const dlg = document.getElementById(id);
        if (!dlg || dlg.open) return;
        if (opts && opts.stateType) {
            const sel = dlg.querySelector('select[name="StateType"]');
            if (sel) sel.value = opts.stateType;
        }
        dlg.showModal();
        const first = dlg.querySelector('[autofocus], input[type="text"]');
        if (first) first.focus();
    }
    document.addEventListener('click', function (e) {
        const opener = e.target.closest('[data-open-dialog]');
        if (opener) {
            e.preventDefault();
            openDialog(opener.getAttribute('data-open-dialog'), { stateType: opener.getAttribute('data-state-type') });
            return;
        }
        if (e.target.closest('[data-close-dialog]')) {
            const dlg = e.target.closest('dialog');
            if (dlg) dlg.close();
            return;
        }
        if (e.target.tagName === 'DIALOG') e.target.close();
        const copy = e.target.closest('[data-copy-text]');
        if (copy && navigator.clipboard) {
            navigator.clipboard.writeText(copy.getAttribute('data-copy-text')).then(function () {
                if (window.copiedFeedback) window.copiedFeedback(copy);
            });
        }
    });

    // Ctrl/Cmd+Enter submits the form of the focused field.
    document.addEventListener('keydown', function (e) {
        if ((e.metaKey || e.ctrlKey) && e.key === 'Enter' && e.target.form) {
            e.preventDefault();
            e.target.form.requestSubmit();
        }
    });

    // Shortcuts: C = new issue, / = search (ignored while typing).
    document.addEventListener('keydown', function (e) {
        const t = e.target;
        if (e.metaKey || e.ctrlKey || e.altKey) return;
        if (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
        if (e.key === 'c' || e.key === 'C') {
            if (document.getElementById('new-issue')) {
                e.preventDefault();
                openDialog('new-issue');
            }
        } else if (e.key === '/') {
            const s = document.querySelector('[data-search]');
            if (s) { e.preventDefault(); s.focus(); }
        }
    });

    // Auto-submit pickers: change on select/checkbox, change (blur) on inputs.
    document.addEventListener('change', function (e) {
        const el = e.target;
        if (!el.form) return;
        if (el.hasAttribute('data-autosubmit') || el.hasAttribute('data-autosubmit-change')) {
            const msg = el.form.getAttribute('data-confirm');
            if (msg) {
                // The shared in-app dialog asks; a refusal puts the control back.
                window.openawsConfirm({ message: msg, danger: false }).then(function (ok) {
                    if (ok) el.form.requestSubmit();
                }).catch(function () { el.form.reset(); });
                return;
            }
            if (el.form.requestSubmit) el.form.requestSubmit(); else el.form.submit();
        }
    });

    // Inline title/description editor: show Save only when dirty. Delegated
    // so content re-rendered by the Refresh control is covered too.
    document.addEventListener('input', function (e) {
        const form = e.target.closest && e.target.closest('[data-inline-edit]');
        if (form) form.classList.add('ot-dirty');
    });

    // Board drag & drop: dropping a card on a column POSTs the column's field.
    // Bound again when the Refresh control re-renders the page.
    initBoard();
    document.addEventListener('openaws:refresh', initBoard);

    function initBoard() {
        const board = document.querySelector('.ot-board');
        if (!board || board.dataset.otBoard) return;
        board.dataset.otBoard = '1';
        const moveBase = board.getAttribute('data-move-base');
        let dragged = null;
        board.addEventListener('dragstart', function (e) {
            const card = e.target.closest('.ot-card');
            if (!card) return;
            dragged = card;
            card.classList.add('ot-dragging');
            board.setAttribute('aria-busy', 'true'); // pauses auto-refresh
            e.dataTransfer.effectAllowed = 'move';
            e.dataTransfer.setData('text/plain', card.getAttribute('data-issue'));
        });
        board.addEventListener('dragend', function () {
            if (dragged) dragged.classList.remove('ot-dragging');
            board.removeAttribute('aria-busy');
            dragged = null;
            board.querySelectorAll('.ot-drop-target').forEach(function (z) { z.classList.remove('ot-drop-target'); });
        });
        board.addEventListener('dragover', function (e) {
            const zone = e.target.closest('[data-dropzone]');
            if (!zone || !dragged) return;
            e.preventDefault();
            board.querySelectorAll('.ot-drop-target').forEach(function (z) { if (z !== zone) z.classList.remove('ot-drop-target'); });
            zone.classList.add('ot-drop-target');
            const after = cardAfter(zone, e.clientY);
            if (after) zone.insertBefore(dragged, after); else zone.appendChild(dragged);
        });
        board.addEventListener('drop', function (e) {
            const zone = e.target.closest('[data-dropzone]');
            if (!zone || !dragged) return;
            e.preventDefault();
            const column = zone.closest('.ot-column');
            const card = dragged;
            const body = new URLSearchParams();
            body.set('Field', column.getAttribute('data-field'));
            body.set('Value', column.getAttribute('data-value'));
            body.set('SortOrder', String(sortOrderFor(card)));
            fetch(uiPath(moveBase + encodeURIComponent(card.getAttribute('data-issue')) + '/move'), {
                method: 'POST',
                headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'Accept': 'application/json' },
                body: body.toString(),
                credentials: 'same-origin',
            }).then(function (r) {
                return r.json().then(function (data) {
                    if (!r.ok) throw new Error(data.error || ('HTTP ' + r.status));
                    window.location.reload();
                });
            }).catch(function (err) {
                alert('Could not move issue: ' + err.message);
                window.location.reload();
            });
        });
    }

    function cardAfter(zone, y) {
        const cards = Array.prototype.slice.call(zone.querySelectorAll('.ot-card:not(.ot-dragging)'));
        for (let i = 0; i < cards.length; i++) {
            const box = cards[i].getBoundingClientRect();
            if (y < box.top + box.height / 2) return cards[i];
        }
        return null;
    }

    // Manual order: midpoint between the neighbours' sort orders.
    function sortOrderFor(card) {
        const prev = card.previousElementSibling, next = card.nextElementSibling;
        const p = prev ? parseFloat(prev.getAttribute('data-sort')) : NaN;
        const n = next ? parseFloat(next.getAttribute('data-sort')) : NaN;
        if (!isNaN(p) && !isNaN(n)) return (p + n) / 2;
        if (!isNaN(p)) return p + 1000;
        if (!isNaN(n)) return n - 1000;
        return Date.now();
    }
})();
