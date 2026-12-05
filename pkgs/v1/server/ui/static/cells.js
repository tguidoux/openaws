// Copy buttons of long table values ({{copyCell}}): <button class="cell-copy"
// data-copy-value="..."> copies the full value and shows a check mark.
document.addEventListener('click', function(e) {
    const btn = e.target.closest && e.target.closest('.cell-copy[data-copy-value]');
    if (!btn || !navigator.clipboard) return;
    e.preventDefault();
    navigator.clipboard.writeText(btn.getAttribute('data-copy-value')).then(function() {
        btn.classList.add('is-copied');
        if (window.openawsAnnounce) window.openawsAnnounce('Copied to clipboard');
        setTimeout(function() { btn.classList.remove('is-copied'); }, 1600);
    });
});
