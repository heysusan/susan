/** Feuille de style de <nexus-requests-page> : jetons Positronic de positronic.css (tools/DESIGN.md), d'abord pour un téléphone. */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }
  .controls { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2) var(--pos-s4); }
  main { width: 100%; max-width: 760px; margin: 0 auto; padding: var(--pos-s6) var(--pos-s4); }
  main:focus { outline: none; }
  h2 { margin: 0 0 var(--pos-s2); font-size: var(--pos-fs-lg); font-weight: 600; }
  h3 { margin: var(--pos-s6) 0 var(--pos-s2); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-muted); }
  .lead { max-width: 64ch; color: var(--pos-muted); }
  code { font: 400 var(--pos-fs-sm) var(--pos-mono); overflow-wrap: anywhere; }

  /* une demande : une carte pos-card */
  .request + .request { margin-top: var(--pos-s3); }
  .request.linked { border-left: 3px solid var(--pos-accent); }
  .meta { display: flex; flex-wrap: wrap; gap: var(--pos-s1) var(--pos-s3); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .kind { font-weight: 600; color: var(--pos-ink); }
  .overdue { font-weight: 600; color: var(--pos-err); }
  .question { margin-top: var(--pos-s2); font-size: var(--pos-fs-lg); font-weight: 500; overflow-wrap: anywhere; }
  .consequence { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); color: var(--pos-muted); }

  form { margin-top: var(--pos-s3); }
  fieldset { margin: 0; padding: 0; border: 0; min-width: 0; }
  legend { padding: 0; font-size: var(--pos-fs-sm); font-weight: 500; }
  .option { display: flex; align-items: center; gap: var(--pos-s3); min-height: 44px; padding: var(--pos-s1) 0; }
  .option input { width: 20px; height: 20px; margin: 0; flex: none; accent-color: var(--pos-accent); }
  .recommended { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  label { font-size: var(--pos-fs-sm); font-weight: 500; }
  input[type="text"] { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 44px; padding: var(--pos-s2) var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
                       border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; }
  input[type="text"]:focus { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  .error { margin-top: var(--pos-s2); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .submit { margin-top: var(--pos-s3); }

  button { display: inline-flex; align-items: center; justify-content: center; min-height: 44px; padding: 0 var(--pos-s4); border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control);
           background: var(--pos-paper); color: var(--pos-ink); font: 500 var(--pos-fs-body)/1 var(--pos-font); cursor: pointer;
           transition: background-color 120ms ease, transform 120ms var(--pos-ease-out); }
  button:active:not(:focus-visible) { transform: scale(0.97); }
  button:focus-visible, input:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  button:disabled { opacity: .4; cursor: not-allowed; }
  .primary { background: var(--pos-accent); border-color: var(--pos-accent); color: var(--pos-on-accent); }
  @media (hover: hover) and (pointer: fine) {
    button:hover { background: var(--pos-surface); }
    .primary:hover { background: var(--pos-accent-strong); border-color: var(--pos-accent-strong); }
    button:disabled:hover { background: var(--pos-paper); }
  }
  @media (min-width: 640px) { main { padding: var(--pos-s8) var(--pos-s6); } button, .option { min-height: 36px; } input[type="text"] { min-height: 36px; } }

  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .empty-title { font-weight: 600; color: var(--pos-ink); }
  .empty p + p { margin-top: var(--pos-s1); }
  .sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  .skeleton-row { display: flex; gap: var(--pos-s4); padding: var(--pos-s4) 0; border-bottom: 1px solid var(--pos-line); }
  .skeleton-bar { display: block; height: 12px; border-radius: 4px; background: var(--pos-line); animation: pulse 1.4s ease-in-out infinite; }
  .w-a { width: 25%; } .w-b { width: 55%; }
  @keyframes pulse { 50% { opacity: .5; } }

  .notice { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s3); margin-bottom: var(--pos-s4); padding: var(--pos-s3) var(--pos-s4); border-radius: var(--pos-radius-control); border-left: 3px solid var(--pos-accent); background: var(--pos-surface); }
  .notice.err { border-left-color: var(--pos-err); background: var(--pos-err-tint); }
  .notice button { flex: none; margin-left: auto; }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .problem p + p { margin-top: var(--pos-s2); }
  .problem button { margin-top: var(--pos-s3); }
  @media (prefers-reduced-motion: reduce) { * { animation: none !important; transition: none !important; } }
`;

/** La feuille de la page, construite une fois et adoptée par chaque instance. */
export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
