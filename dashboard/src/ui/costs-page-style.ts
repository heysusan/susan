/** Feuille de style de <nexus-costs-page> : jetons Positronic de positronic.css (tools/DESIGN.md). */

export const STYLE = `
  * { box-sizing: border-box; }
  :host { display: block; background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
  p { margin: 0; }

  main { width: 100%; max-width: 1200px; margin: 0 auto; padding: var(--pos-s8) var(--pos-s6); }
  h2 { margin: 0 0 var(--pos-s4); font-size: var(--pos-fs-lg); font-weight: 600; }
  h3 { margin: 0 0 var(--pos-s3); font-size: var(--pos-fs-body); font-weight: 600; }
  section + section { margin-top: var(--pos-s8); }

  .total { display: grid; grid-template-columns: max-content 1fr; gap: var(--pos-s2) var(--pos-s4); margin: 0; }
  .total dt { font-weight: 500; color: var(--pos-muted); }
  .total dd { margin: 0; overflow-wrap: anywhere; }
  .total dt:last-of-type, .total dd:last-of-type { font-weight: 600; color: var(--pos-ink); }

  .tables { display: grid; grid-template-columns: 1fr 1fr; gap: var(--pos-s8); margin-top: var(--pos-s8); }
  .tables section + section { margin-top: 0; }
  .wide { grid-column: 1 / -1; }
  @media (max-width: 960px) { .tables { grid-template-columns: 1fr; } }

  /* les tableaux renvoient leurs cellules à la ligne au lieu de défiler */
  table { width: 100%; border-collapse: collapse; table-layout: fixed; }
  th { text-align: left; padding: var(--pos-s2) var(--pos-s3); border-bottom: 1px solid var(--pos-line); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-muted); overflow-wrap: anywhere; }
  td, tbody th { text-align: left; padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); vertical-align: top; overflow-wrap: anywhere; }
  tbody th { font-size: var(--pos-fs-body); font-weight: 600; color: var(--pos-ink); }
  tbody tr:last-child td, tbody tr:last-child th { border-bottom: 0; }
  .muted { color: var(--pos-muted); }
  /* la colonne Budget porte deux jauges et leurs chiffres : elle prend la place que les montants n'occupent pas */
  .projects th:last-child { width: 42%; }

  .sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
  .empty { padding: var(--pos-s6) 0; color: var(--pos-muted); }
  .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  a, button { min-height: 36px; }
`;

export const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);
