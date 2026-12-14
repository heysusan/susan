// Classes shared by the components, set on native elements (design.md, "La feuille partagée et pos-tabs").
export const POSITRONIC_SHEET = new CSSStyleSheet();
POSITRONIC_SHEET.replaceSync(`
.pos-card { background: var(--pos-paper); box-shadow: var(--pos-shadow); border: 1px solid var(--pos-edge);
            border-radius: var(--pos-radius-card); padding: var(--pos-card-padding); }
.pos-card-header { display: flex; align-items: center; justify-content: space-between; gap: var(--pos-s3);
                   margin-bottom: var(--pos-s4); }
.pos-card-header h2 { margin: 0; font-size: var(--pos-fs-lg); font-weight: 600; }
.pos-card-tools { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
.pos-button { display: inline-flex; align-items: center; justify-content: center; gap: var(--pos-s2); min-height: 36px;
              padding: 0 var(--pos-s4); border-radius: var(--pos-radius-control); font: inherit; font-weight: 500;
              text-decoration: none; cursor: pointer; transition: transform var(--pos-dur-press) var(--pos-ease-out); }
.pos-button:active:not(:focus-visible) { transform: scale(0.97); }
.pos-chip { display: inline-flex; align-items: center; gap: var(--pos-s2); min-height: 36px; padding: 0 var(--pos-s3);
            border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control); background: var(--pos-paper);
            color: var(--pos-ink); font: inherit; font-weight: 500; cursor: pointer;
            transition: transform var(--pos-dur-press) var(--pos-ease-out); }
.pos-chip:active:not(:focus-visible) { transform: scale(0.97); }
.pos-chip[aria-pressed="true"] { background: var(--pos-accent-tint); color: var(--pos-accent-strong); border-color: transparent; }
.pos-status { font-weight: 500; white-space: nowrap; }
.pos-status.status-running, .pos-status.status-waiting { color: var(--pos-accent); }
.pos-status.status-completed { color: var(--pos-ok); }
.pos-status.status-failed, .pos-status.status-lost { color: var(--pos-err); }
.pos-status.status-answered, .pos-status.status-cancelled, .pos-status.status-pending, .pos-status.status-unknown {
  color: var(--pos-muted); }
.pos-icon { display: inline-flex; align-items: center; justify-content: center; flex: none;
            border-radius: var(--pos-radius-icon); background: var(--pos-accent-tint); color: var(--pos-accent); }
.pos-icon[data-tone="alert"] { background: var(--pos-err-tint); color: var(--pos-err); }
.pos-stat { display: flex; align-items: center; gap: var(--pos-s4); }
.pos-stat .pos-icon { width: var(--pos-icon-box-stat); height: var(--pos-icon-box-stat); }
button:has(> .pos-btn-icon) { display: inline-flex; align-items: center; gap: var(--pos-s2); }
.pos-btn-icon { display: inline-flex; flex: none; }
.pos-btn-icon svg { width: 16px; height: 16px; }
.pos-stale { margin: 0; font-size: var(--pos-fs-sm); color: var(--pos-muted); }
@media (prefers-reduced-motion: reduce) {
  .pos-button:active:not(:focus-visible), .pos-chip:active:not(:focus-visible) { transform: none; }
}
`);
