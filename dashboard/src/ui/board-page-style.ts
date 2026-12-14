/** Style sheet of <nexus-board-page>: Positronic tokens of positronic.css (tools/DESIGN.md), phone first. */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }
  h3, h4 { margin: 0; font-size: var(--pos-fs-body); font-weight: 600; }
  h5 { margin: 0; font-size: var(--pos-fs-body); font-weight: 600; }
  .visually-hidden { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  :focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  button { font: inherit; }
  button:disabled { opacity: .4; cursor: not-allowed; }
  .primary { background: var(--pos-accent); border: 1px solid var(--pos-accent); color: var(--pos-on-accent); }
  a { color: var(--pos-accent); font-weight: 500; border-radius: 2px; overflow-wrap: anywhere; }
  input, select, textarea { min-height: 36px; padding: 0 var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
                            border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; }
  input:focus-visible, select:focus-visible, textarea:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }

  /* top of the page: the count of the cards, the search, « Nouvelle idée » */
  .top { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: var(--pos-s3); margin-bottom: var(--pos-s4); }
  .summary { font-size: var(--pos-fs-lg); font-weight: 600; }
  .top-tools { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
  .top-tools input { width: min(280px, 100%); }

  /* filters: the header of the card, the clients, the priorities */
  .field { display: flex; align-items: center; gap: var(--pos-s2); }
  .field label { font-size: var(--pos-fs-sm); color: var(--pos-muted); font-weight: 500; }
  .filters { display: grid; gap: var(--pos-s3); padding-bottom: var(--pos-s4); margin-bottom: var(--pos-s4); border-bottom: 1px solid var(--pos-line); }
  .clients, .priorities, .views, .suggestions, .selected { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
  .selected { margin: 0; padding: 0; list-style: none; }
  .filter-label { font-size: var(--pos-fs-sm); font-weight: 600; letter-spacing: .04em; text-transform: uppercase; color: var(--pos-muted); }
  .client-chip { display: inline-flex; align-items: center; gap: var(--pos-s1); min-height: 36px; padding-left: var(--pos-s3);
                 border-radius: var(--pos-radius-control); background: var(--pos-accent-tint); color: var(--pos-accent-strong); font-weight: 500; }
  .client-chip .remove { min-width: 36px; min-height: 36px; padding: 0; border: 0; border-radius: var(--pos-radius-control); background: none; color: inherit; cursor: pointer; }
  .add-client input { width: 180px; }
  .suggestion { border-style: dashed; color: var(--pos-muted); }
  .view-form { display: grid; gap: var(--pos-s2); max-width: 420px; }
  .view-form label { display: block; font-size: var(--pos-fs-sm); font-weight: 500; }
  .view-form input { display: block; width: 100%; margin-top: var(--pos-s1); }

  /* the columns: stacked below 960 px, side by side above, the board scrolling sideways */
  .board { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--pos-s3); }
  @media (min-width: 960px) {
    .board { grid-auto-flow: column; grid-template-columns: none; grid-auto-columns: minmax(272px, 1fr); overflow-x: auto; padding-bottom: var(--pos-s2); }
  }
  .column { min-width: 0; display: grid; align-content: start; gap: var(--pos-s2); padding: var(--pos-s3); border-radius: var(--pos-radius-card); background: var(--pos-surface); }
  .column > :first-child { display: flex; align-items: baseline; gap: var(--pos-s1); padding: 0 var(--pos-s1); }
  .count { margin-left: auto; color: var(--pos-muted); font-weight: 500; font-variant-numeric: tabular-nums; }
  .cards { display: grid; gap: var(--pos-s2); }
  .more { justify-self: start; }
  .empty { padding: 0 var(--pos-s1); color: var(--pos-muted); font-size: var(--pos-fs-sm); }

  /* the lanes: a heading, then the seven columns of the lane */
  .lanes { display: grid; gap: var(--pos-s6); }
  .lane > h3 { display: flex; align-items: baseline; gap: var(--pos-s2); margin-bottom: var(--pos-s2); font-size: var(--pos-fs-lg); }
  .lane > h3 .count { margin-left: 0; }
  .lane > h3 .mono { font-family: var(--pos-mono); font-size: var(--pos-fs-body); }
  .lane > .preparation { margin-bottom: var(--pos-s2); }
  .cards .preparation { margin-top: var(--pos-s2); }
  .more-lanes { display: flex; flex-wrap: wrap; gap: var(--pos-s2); }

  /* a card */
  .card { min-width: 0; display: grid; gap: var(--pos-s1); padding: var(--pos-s3) var(--pos-s4); border-radius: var(--pos-radius-control); }
  .card-top { display: flex; align-items: center; gap: var(--pos-s2); min-width: 0; }
  .priority { flex: none; padding: 0 var(--pos-s2); border-radius: 999px; font-size: var(--pos-fs-sm); font-weight: 600; line-height: 20px; }
  .priority[data-priority="P0"] { background: var(--pos-err-tint); color: var(--pos-err); }
  .priority[data-priority="P1"] { background: color-mix(in srgb, var(--pos-warn) 14%, var(--pos-paper)); color: var(--pos-warn); }
  .priority[data-priority="P2"] { background: var(--pos-accent-tint); color: var(--pos-accent-strong); }
  .priority[data-priority="P3"] { background: var(--pos-surface); color: var(--pos-muted); }
  .repo, .change { min-width: 0; font-family: var(--pos-mono); font-size: var(--pos-fs-sm); color: var(--pos-muted); overflow-wrap: anywhere; }
  a.repo { text-decoration: underline; text-underline-offset: 2px; }
  a.repo:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  .title { overflow-wrap: anywhere; }
  .milestone { justify-self: start; padding: 0 var(--pos-s2); border: 1px solid var(--pos-line-strong); border-radius: 999px; font-size: var(--pos-fs-sm); line-height: 20px; }
  .milestone.none { border-style: dashed; color: var(--pos-muted); }
  .milestone.late { border-color: var(--pos-err); }
  .late-mark { color: var(--pos-err); font-weight: 600; }
  .last-run { font-size: var(--pos-fs-sm); }
  .last-run .status-running, .last-run .status-waiting { color: var(--pos-accent); }
  .last-run .status-completed { color: var(--pos-ok); }
  .last-run .status-failed, .last-run .status-lost { color: var(--pos-err); }
  .last-run .status-pending, .last-run .status-cancelled, .last-run .status-unknown { color: var(--pos-muted); }
  .last-run > span { font-weight: 500; }
  .progress-bar { height: 4px; margin-top: var(--pos-s1); border-radius: 2px; background: var(--pos-line); overflow: hidden; }
  .progress-bar > span { display: block; height: 100%; background: var(--pos-accent); }
  .stage { margin-top: var(--pos-s1); font-weight: 500; }
  .actions { display: grid; gap: var(--pos-s2); margin-top: var(--pos-s2); }
  .offer { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
  .estimate, .message { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .message { margin-top: var(--pos-s1); }
  .message.err { padding: var(--pos-s2) var(--pos-s3); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); color: var(--pos-ink); }

  /* the panel « Modifier » of a card: the priority and the milestone */
  .plan-edit { display: grid; gap: var(--pos-s2); margin-top: var(--pos-s1); }
  .plan-toggle { justify-self: start; min-height: 36px; }
  .plan { display: grid; gap: var(--pos-s2); }
  .plan-field { display: grid; gap: var(--pos-s1); }
  .plan-field select { width: 100%; min-width: 0; }
  .plan-note { font-size: var(--pos-fs-sm); color: var(--pos-muted); }

  form { display: grid; gap: var(--pos-s2); margin-top: var(--pos-s2); }
  .add-client { margin: 0; }
  label { font-size: var(--pos-fs-sm); font-weight: 500; }
  textarea { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 44px; padding: var(--pos-s2) var(--pos-s3); }
  [aria-invalid="true"] { border-color: var(--pos-err); }
  .error { font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }

  /* the discussion panel: full width below 960 px, a side panel above */
  .discussion { position: fixed; top: 0; bottom: 0; right: 0; z-index: var(--pos-z-nav-drawer); width: 100%; overflow-y: auto; display: grid; align-content: start; gap: var(--pos-s3);
                padding: var(--pos-s4); background: var(--pos-paper); border-left: 1px solid var(--pos-line-strong); }
  @media (min-width: 960px) { .discussion { width: 480px; } }
  .discussion-head { display: flex; align-items: center; justify-content: space-between; gap: var(--pos-s3); }
  .discussion-head h2 { margin: 0; overflow-wrap: anywhere; }
  .discussion form { margin-top: 0; }

  .notice { margin-top: var(--pos-s3); padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-accent); border-radius: var(--pos-radius-control); background: var(--pos-surface); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  @media (hover: hover) and (pointer: fine) {
    .pos-chip:hover:not(:disabled), .client-chip .remove:hover { background: var(--pos-surface); }
    .pos-chip[aria-pressed="true"]:hover { background: var(--pos-accent-tint); }
  }
  @media (prefers-reduced-motion: reduce) { * { animation-name: none !important; transition-property: opacity !important; } }
`;

/** The sheet of the page, built once and adopted by each instance. */
export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
