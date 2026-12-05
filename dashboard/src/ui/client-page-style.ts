/** Style sheet of <nexus-client-page>: Positronic tokens of positronic.css (tools/DESIGN.md). */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-page); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p, h2, h3 { margin: 0; }
  .page { width: 100%; max-width: 1440px; margin: 0 auto; padding: var(--pos-s6); display: grid; gap: var(--pos-s6); }
  .mono { font-family: var(--pos-mono); overflow-wrap: anywhere; }

  /* en-tête du client */
  .client-head { display: flex; flex-wrap: wrap; align-items: flex-end; justify-content: space-between; gap: var(--pos-s4); }
  .client-name { font: 600 var(--pos-fs-xl) var(--pos-mono); overflow-wrap: anywhere; }
  .subtitle { margin-top: var(--pos-s1); color: var(--pos-muted); }
  .head-actions { display: flex; flex-wrap: wrap; gap: var(--pos-s2); }
  .pos-button:focus-visible, a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }

  /* milestones */
  .section-title { margin-bottom: var(--pos-s3); font-size: var(--pos-fs-lg); font-weight: 600; }
  .milestones { display: grid; grid-template-columns: repeat(auto-fill, minmax(240px, 1fr)); gap: var(--pos-s4); }
  .milestone-card { display: grid; gap: var(--pos-s2); align-content: start; }
  .milestone-card h3 { font-size: var(--pos-fs-body); font-weight: 600; overflow-wrap: anywhere; }
  .due { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .due.late { color: var(--pos-err); font-weight: 500; }
  .bar { height: 6px; border-radius: 3px; background: var(--pos-line); overflow: hidden; }
  .bar span { display: block; height: 100%; background: var(--pos-accent); }
  .progress, .repositories, .source { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .repositories { font-family: var(--pos-mono); overflow-wrap: anywhere; }

  /* états */
  .notice, .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .problem p + p, .empty p + p { margin-top: var(--pos-s1); }
  .problem .pos-button, .problem a, .empty .pos-button { margin-top: var(--pos-s3); }
  .pos-button { border: 1px solid var(--pos-line-strong); background: var(--pos-paper); color: var(--pos-ink); }
  .pos-button.primary { background: var(--pos-accent); border-color: var(--pos-accent); color: var(--pos-on-accent); }
  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .empty-title { font-weight: 600; color: var(--pos-ink); }
  @media (max-width: 560px) { .page { padding: var(--pos-s4); } }
`;

export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
