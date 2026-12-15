/** Style sheet of <nexus-change-page>: Positronic tokens of positronic.css (tools/DESIGN.md). */

export const STYLE = `
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }

  main { width: 100%; max-width: 1200px; margin: 0 auto; padding: var(--pos-s8) var(--pos-s6); }
  h2 { margin: 0 0 var(--pos-s2); font-size: var(--pos-fs-lg); font-weight: 600; overflow-wrap: anywhere; }
  h3 { margin: 0 0 var(--pos-s3); font-size: var(--pos-fs-body); font-weight: 600; }
  h4 { margin: var(--pos-s4) 0 var(--pos-s2); font-size: var(--pos-fs-sm); font-weight: 600; }
  section { margin-top: var(--pos-s8); }
  ul { margin: 0; padding-left: var(--pos-s6); }
  li { overflow-wrap: anywhere; }
  li + li { margin-top: var(--pos-s3); }
  .meta, .muted { color: var(--pos-muted); font-size: var(--pos-fs-sm); overflow-wrap: anywhere; }
  code { font-family: var(--pos-font-mono, monospace); }

  a { color: var(--pos-accent); font-weight: 500; border-radius: 2px; display: inline-flex; align-items: center; min-height: 36px; }
  a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }

  form { display: grid; gap: var(--pos-s3); max-width: 32rem; margin-top: var(--pos-s6); }
  label { display: block; font-size: var(--pos-fs-sm); font-weight: 500; }
  input { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 44px; padding: var(--pos-s2) var(--pos-s3); background: var(--pos-paper); color: var(--pos-ink);
          border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; }
  input:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  [aria-invalid="true"] { border-color: var(--pos-err); }
  .error { margin-top: var(--pos-s1); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-err); }
  .error:empty, .status:empty { display: none; }
  form .pos-button { justify-self: start; }
  @media (min-width: 640px) { input { min-height: 36px; } }

  .notice { margin-top: var(--pos-s4); padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-accent); border-radius: var(--pos-radius-control); background: var(--pos-surface); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  @media (prefers-reduced-motion: reduce) { * { animation: none; transition: opacity var(--pos-dur-press) linear; } }
`;

export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
