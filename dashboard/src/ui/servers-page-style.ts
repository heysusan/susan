/** Feuille de style de <nexus-servers-page> : jetons Positronic de positronic.css (tools/DESIGN.md). */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }

  .controls { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2) var(--pos-s4); }
  main { width: 100%; max-width: 880px; margin: 0 auto; padding: var(--pos-s8) var(--pos-s6); }
  main:focus { outline: none; }
  section + section { margin-top: var(--pos-s8); }
  h2 { margin: 0 0 var(--pos-s3); font-size: var(--pos-fs-lg); font-weight: 600; }
  .lead { max-width: 64ch; color: var(--pos-muted); }

  /* tableau des serveurs : des filets, pas de cartes */
  table { width: 100%; border-collapse: collapse; margin-top: var(--pos-s4); }
  th { text-align: left; padding: var(--pos-s2) var(--pos-s3); border-bottom: 1px solid var(--pos-line); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-muted); }
  td, tbody th { text-align: left; padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); vertical-align: top; }
  tbody th { font-size: var(--pos-fs-body); font-weight: 600; color: var(--pos-ink); }
  tbody tr:last-child td, tbody tr:last-child th { border-bottom: 0; }
  td.actions { text-align: right; white-space: nowrap; }
  code { font: 400 var(--pos-fs-sm) var(--pos-mono); }
  .url code { color: var(--pos-ink); overflow-wrap: anywhere; }
  .state { font-weight: 500; white-space: nowrap; }
  .state-reachable { color: var(--pos-ok); }
  .state-unreachable { color: var(--pos-err); }
  .state-unknown { color: var(--pos-muted); }
  .hint { margin-top: var(--pos-s1); max-width: 44ch; font-size: var(--pos-fs-sm); font-weight: 400; color: var(--pos-muted); white-space: normal; }
  [aria-busy="true"] .state { opacity: .6; }

  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .empty-title { font-weight: 600; color: var(--pos-ink); }
  .empty p + p { margin-top: var(--pos-s1); }
  .empty code { display: inline-block; margin-top: var(--pos-s2); padding: var(--pos-s1) var(--pos-s3); border-radius: 4px; background: var(--pos-surface); color: var(--pos-ink); }
  .sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  .skeleton-row { display: flex; gap: var(--pos-s4); padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards; }
  .skeleton-bar { display: block; height: 12px; border-radius: 4px; background: var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards, pulse 1.4s ease-in-out 450ms infinite; }
  .w-name { width: 20%; } .w-url { width: 40%; } .w-state { width: 15%; }
  @keyframes pulse { 50% { opacity: .5; } }
  @keyframes skeleton-in { from { opacity: 0; } }

  /* formulaire : un libellé, un champ, une aide, une erreur au champ */
  form { max-width: 480px; margin-top: var(--pos-s4); }
  .field + .field { margin-top: var(--pos-s4); }
  label { display: block; font-size: var(--pos-fs-sm); font-weight: 500; }
  .help { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  input { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 36px; padding: var(--pos-s2) var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
          border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; transition: border-color 150ms ease; }
  input:focus { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  input[aria-invalid="true"] { border-color: var(--pos-err); }
  .error { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .form-error { margin-top: var(--pos-s4); padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .submit { margin-top: var(--pos-s6); }

  /* boutons : secondaire par défaut (filet), principal en accent, suppression en rouge */
  button { display: inline-flex; align-items: center; justify-content: center; min-height: 36px; padding: 0 var(--pos-s4); border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control);
           background: var(--pos-paper); color: var(--pos-ink); font: 500 var(--pos-fs-body)/1 var(--pos-font); cursor: pointer;
           transition: background-color 120ms ease, transform 120ms var(--pos-ease-out); }
  button:active { transform: scale(.98); }
  button:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  button:disabled { opacity: .4; cursor: not-allowed; }
  button:disabled:active { transform: none; }
  .primary { background: var(--pos-accent); border-color: var(--pos-accent); color: var(--pos-on-accent); }
  .danger { color: var(--pos-err); }
  @media (hover: hover) and (pointer: fine) {
    button:hover { background: var(--pos-surface); }
    .primary:hover { background: var(--pos-accent-strong); border-color: var(--pos-accent-strong); }
    .danger:hover { background: var(--pos-err-tint); }
    button:disabled:hover { background: var(--pos-paper); }
  }

  /* messages */
  .notice { display: flex; align-items: center; gap: var(--pos-s3); margin-bottom: var(--pos-s6); padding: var(--pos-s3) var(--pos-s4); border-radius: var(--pos-radius-control); border-left: 3px solid var(--pos-accent); background: var(--pos-surface); }
  .notice.err { border-left-color: var(--pos-err); background: var(--pos-err-tint); }
  .notice button { flex: none; margin-left: auto; min-height: 32px; }
  .notice.enter { animation: notice-in 200ms var(--pos-ease-out); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .problem p + p { margin-top: var(--pos-s2); }
  @keyframes notice-in { from { opacity: 0; transform: translateY(-4px); } }

  @media (max-width: 700px) {
    table, tbody, tr, th, td { display: block; }
    thead { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
    tbody tr { padding: var(--pos-s3) 0; border-bottom: 1px solid var(--pos-line); }
    tbody th, td { padding: var(--pos-s1) 0; border: 0; }
    td.actions { text-align: left; padding-top: var(--pos-s2); }
  }
  @media (prefers-reduced-motion: reduce) {
    button { transition-property: background-color; }
    button:active { transform: none; }
    .skeleton-bar { animation: skeleton-in 150ms ease 300ms backwards; }
    @keyframes notice-in { from { opacity: 0; } }
  }
`;

/** La feuille de la page, construite une fois et adoptée par chaque instance. */
export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
