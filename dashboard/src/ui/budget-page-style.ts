/** Feuille de style de <nexus-budget-page> : jetons Positronic de positronic.css (tools/DESIGN.md). */

export const STYLE = `
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }

  main { width: 100%; max-width: 1200px; margin: 0 auto; padding: var(--pos-s8) var(--pos-s6); }
  h2 { margin: 0 0 var(--pos-s4); font-size: var(--pos-fs-lg); font-weight: 600; overflow-wrap: anywhere; }
  h3 { margin: 0 0 var(--pos-s3); font-size: var(--pos-fs-body); font-weight: 600; }
  section { margin-top: var(--pos-s8); }
  ul { margin: 0; padding-left: var(--pos-s6); }
  li + li { margin-top: var(--pos-s1); }

  [role="meter"] { padding: var(--pos-s2) var(--pos-s3); border-left: 3px solid var(--gauge-color); overflow-wrap: anywhere; }
  [role="meter"] + [role="meter"] { margin-top: var(--pos-s2); }
  .pill { font-weight: 600; }

  a { color: var(--pos-accent); font-weight: 500; border-radius: 2px; display: inline-flex; align-items: center; min-height: 36px; }
  a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }

  form { display: grid; gap: var(--pos-s3); max-width: 32rem; }
  label { display: block; font-size: var(--pos-fs-sm); font-weight: 500; }
  input { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 44px; padding: var(--pos-s2) var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
          border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; }
  input:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  [aria-invalid="true"] { border-color: var(--pos-err); }
  .hint { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .error { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .error:empty, .status:empty { display: none; }
  button { justify-self: start; min-height: 44px; padding: var(--pos-s2) var(--pos-s4); border: 1px solid var(--pos-accent); border-radius: var(--pos-radius-control);
           background: var(--pos-accent); color: var(--pos-on-accent); font: inherit; font-weight: 500; cursor: pointer; }
  button:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  @media (min-width: 640px) { input, button { min-height: 36px; } }

  .notice { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-accent); border-radius: var(--pos-radius-control); background: var(--pos-surface); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .problem p + p { margin-top: var(--pos-s2); }
  .empty { color: var(--pos-muted); }
`;

export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
