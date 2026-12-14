/** Feuille de style de <nexus-clients-page> : jetons Positronic de positronic.css (tools/DESIGN.md). */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-page); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }
  .page { width: 100%; max-width: 1280px; margin: 0 auto; padding: var(--pos-s6); }
  .summary { margin: 0 0 var(--pos-s4); font-size: var(--pos-fs-xl); font-weight: 600; }

  /* cartes de chiffres */
  .stats { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: var(--pos-s4); margin-bottom: var(--pos-s6); }
  .pos-stat svg { width: 22px; height: 22px; }
  .figure { font-size: var(--pos-fs-xl); font-weight: 600; font-variant-numeric: tabular-nums; }
  .label { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .scope { font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .stats-problem, .notice { margin-bottom: var(--pos-s4); padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  @media (max-width: 1100px) { .stats { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  @media (max-width: 560px) { .stats { grid-template-columns: minmax(0, 1fr); } }

  /* en-tête de la carte : filtres et recherche */
  .pos-card-header { flex-wrap: wrap; }
  .filters { display: flex; flex-wrap: wrap; gap: var(--pos-s2); }
  .search input { min-height: 36px; width: 220px; padding: 0 var(--pos-s3); border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control);
                  background: var(--pos-paper); color: var(--pos-ink); font: inherit; }
  .search input:focus-visible, .pos-chip:focus-visible, .pos-button:focus-visible, .star:focus-visible, a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }

  /* tableau des clients */
  .table-scroll { overflow-x: auto; }
  table { width: 100%; border-collapse: collapse; }
  thead th { text-align: left; padding: var(--pos-s2) var(--pos-s3); border-bottom: 1px solid var(--pos-line); font-size: var(--pos-fs-sm); font-weight: 500;
             color: var(--pos-muted); text-transform: uppercase; letter-spacing: .04em; white-space: nowrap; }
  td, tbody th { text-align: left; padding: var(--pos-s2) var(--pos-s3); border-bottom: 1px solid var(--pos-line); vertical-align: middle; font-weight: 400; }
  tbody tr:last-child td, tbody tr:last-child th { border-bottom: 0; }
  .num { font-variant-numeric: tabular-nums; }
  .client { color: var(--pos-ink); font: 500 var(--pos-fs-body) var(--pos-mono); text-decoration: none; overflow-wrap: anywhere; }
  .kind { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .awaiting.some { color: var(--pos-accent); font-weight: 600; }
  .muted { color: var(--pos-muted); }
  .milestone.late { color: var(--pos-err); font-weight: 500; }
  .star { display: inline-flex; align-items: center; justify-content: center; min-width: 36px; min-height: 36px; padding: 0; border: 0; border-radius: var(--pos-radius-control);
          background: none; color: var(--pos-muted); cursor: pointer; }
  .star svg { width: 18px; height: 18px; fill: none; }
  .star[aria-pressed="true"] { color: var(--pos-accent); }
  .star[aria-pressed="true"] svg { fill: currentColor; }
  @media (hover: hover) and (pointer: fine) {
    .client:hover { text-decoration: underline; }
    .star:hover, .pos-button:hover:not(:disabled) { background: var(--pos-surface); }
  }

  /* pagination */
  .pager { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--pos-s3); margin-top: var(--pos-s4); }
  .pager .label { font-size: var(--pos-fs-body); }
  .pager-buttons { display: flex; gap: var(--pos-s2); }
  .pos-button { border: 1px solid var(--pos-line-strong); background: var(--pos-paper); color: var(--pos-ink); }
  .pos-button:disabled { opacity: .4; cursor: not-allowed; }

  /* états */
  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .empty-title { font-weight: 600; color: var(--pos-ink); }
  .empty p + p, .problem p + p { margin-top: var(--pos-s1); }
  .empty .pos-button, .problem .pos-button { margin-top: var(--pos-s3); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  .skeleton-row { display: flex; gap: var(--pos-s4); padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards; }
  .skeleton-bar { display: block; height: 12px; border-radius: 4px; background: var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards, pulse 1.4s ease-in-out 450ms infinite; }
  .w-name { width: 25%; } .w-num { width: 10%; } .w-text { width: 30%; }
  @keyframes pulse { 50% { opacity: .5; } }
  @keyframes skeleton-in { from { opacity: 0; } }
  @media (prefers-reduced-motion: reduce) { .skeleton-bar { animation: skeleton-in 150ms ease 300ms backwards; } }
`;

export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
