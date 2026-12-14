/** Feuille de style de <nexus-backlog-page> : jetons Positronic de positronic.css (tools/DESIGN.md), d'abord pour un téléphone. */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }
  h2 { margin: 0 0 var(--pos-s2); font-size: var(--pos-fs-lg); font-weight: 600; }
  h3 { margin: 0; font-size: var(--pos-fs-body); font-weight: 600; overflow-wrap: anywhere; }
  .lead { max-width: 64ch; color: var(--pos-muted); }

  /* une colonne sous 960 px, deux au-delà */
  .cards { display: grid; grid-template-columns: minmax(0, 1fr); gap: var(--pos-s3); margin-top: var(--pos-s4); }
  @media (min-width: 960px) { .cards { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  .idea { min-width: 0; }
  dl { display: grid; grid-template-columns: auto minmax(0, 1fr); gap: var(--pos-s1) var(--pos-s3); margin: var(--pos-s3) 0 0; font-size: var(--pos-fs-sm); }
  dt { color: var(--pos-muted); }
  dd { margin: 0; overflow-wrap: anywhere; }
  .actions { display: flex; flex-wrap: wrap; gap: var(--pos-s2); margin-top: var(--pos-s3); }
  .offer { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); margin-top: var(--pos-s3); }
  .message { margin-top: var(--pos-s3); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .message.err { padding: var(--pos-s2) var(--pos-s3); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); color: var(--pos-ink); }
  a { color: var(--pos-accent); font-weight: 500; border-radius: 2px; }
  a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }

  form { display: grid; gap: var(--pos-s3); margin-top: var(--pos-s3); }
  label { display: block; font-size: var(--pos-fs-sm); font-weight: 500; }
  input, textarea, select { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 44px; padding: var(--pos-s2) var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
                            border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; }
  input:focus-visible, textarea:focus-visible, select:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  [aria-invalid="true"] { border-color: var(--pos-err); }
  .error { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .primary { background: var(--pos-accent); border-color: var(--pos-accent); color: var(--pos-on-accent); }
  button:disabled { opacity: .4; cursor: not-allowed; }
  @media (min-width: 640px) { input, select { min-height: 36px; } }

  .notice { margin-top: var(--pos-s3); padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-accent); border-radius: var(--pos-radius-control); background: var(--pos-surface); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .problem p + p { margin-top: var(--pos-s2); }
  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  @media (prefers-reduced-motion: reduce) { * { animation: none !important; transition-property: opacity !important; } }
`;

/** La feuille de la page, construite une fois et adoptée par chaque instance. */
export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
