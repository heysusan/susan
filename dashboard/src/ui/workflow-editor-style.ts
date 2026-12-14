/** Feuille de style de <nexus-workflow-editor> : jetons Positronic de positronic.css (tools/DESIGN.md). */

export const STYLE = `
  [hidden] { display: none !important; }
  * { box-sizing: border-box; }
  :host { display: block; height: var(--nexus-editor-height, 100vh); background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }

  /* contrôles de l'éditeur, dans l'en-tête de la carte « Workflow » */
  .controls { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2) var(--pos-s4); }
  .bar-field { display: flex; align-items: center; gap: var(--pos-s2); margin: 0; font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .bar-field input, .bar-field select { width: 150px; margin: 0; }

  /* trois colonnes : la carte « Workflow » et ses étapes, la carte du graphe, les propriétés et le YAML en onglets */
  .columns { display: grid; grid-template-columns: minmax(220px, 280px) minmax(0, 1fr) minmax(320px, 420px); gap: var(--pos-s4); height: 100%; min-height: 0; }
  .columns > * { min-width: 0; min-height: 0; }
  .editor-card, .graph-card { display: flex; flex-direction: column; gap: var(--pos-s4); min-height: 0; }
  /* The Workflow card is the narrow column: its fields stack under the title and take the card's width. */
  .editor-card > .pos-card-header { flex-direction: column; align-items: stretch; }
  .editor-card .bar-field { flex: 1 1 100%; flex-direction: column; align-items: stretch; gap: var(--pos-s1); }
  .editor-card .bar-field input, .editor-card .bar-field select { width: 100%; }
  .step-list { margin: 0; padding: 0; list-style: none; overflow: auto; }
  .step-list button { width: 100%; justify-content: flex-start; margin-bottom: var(--pos-s1); border-color: transparent; font-family: var(--pos-mono); font-size: var(--pos-fs-sm); }
  .step-list button[aria-current="true"] { background: var(--pos-accent-tint); color: var(--pos-accent-strong); }
  .properties { overflow: auto; }
  .form { min-height: 0; }

  /* titre de zone : un libellé discret, sans filet ni majuscules */
  h2.section { display: flex; align-items: center; gap: var(--pos-s2); margin: var(--pos-s8) 0 var(--pos-s3); font-size: var(--pos-fs-sm); font-weight: 600; color: var(--pos-muted); }
  h2.section:first-child { margin-top: 0; }
  h2.section > :last-child { margin-left: auto; }
  h2.section select { width: auto; min-height: 32px; margin: 0; }

  /* fiche d'étape ou d'input : un filet, rien d'autre */
  .step { padding: var(--pos-s4); margin-bottom: var(--pos-s3); border: 1px solid var(--pos-line); border-radius: var(--pos-radius-control); }
  .step-head { display: flex; align-items: center; flex-wrap: wrap; gap: var(--pos-s2); }
  .step-name { margin: 0; flex: 1; min-width: 0; font-size: var(--pos-fs-lg); font-weight: 600; overflow-wrap: anywhere; }
  .step-name .name-input { margin: 0; min-height: 32px; padding: 2px var(--pos-s2); border-color: transparent; font-size: var(--pos-fs-lg); font-weight: 600; }
  .pill { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .actions { display: flex; gap: var(--pos-s1); margin-left: auto; }
  .trans { margin-top: var(--pos-s2); padding-top: var(--pos-s2); border-top: 1px solid var(--pos-line); }
  .step small { display: block; margin-top: var(--pos-s4); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .note { margin: var(--pos-s3) 0 0; font-size: var(--pos-fs-sm); color: var(--pos-muted); }

  /* champs : bordure fine, contour accent au focus */
  label { display: block; margin-top: var(--pos-s3); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  input:not([type=checkbox]), select, textarea { display: block; width: 100%; margin-top: var(--pos-s1); min-height: 36px; padding: var(--pos-s2) var(--pos-s3);
        background: var(--pos-paper); color: var(--pos-ink); border: 1px solid var(--pos-field-border); border-radius: var(--pos-radius-control); font: inherit; transition: border-color 150ms ease; }
  input:not([type=checkbox]):focus, select:focus, textarea:focus { outline: 2px solid var(--pos-accent); outline-offset: -1px; border-color: var(--pos-accent); }
  input[type=checkbox] { accent-color: var(--pos-accent); margin-right: var(--pos-s2); }
  textarea { resize: vertical; font-family: var(--pos-mono); font-size: 13px; }

  /* boutons : secondaire par défaut (filet), principal en accent, suppression en rouge */
  button { display: inline-flex; align-items: center; justify-content: center; min-height: 36px; padding: 0 var(--pos-s4); border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control);
           background: var(--pos-paper); color: var(--pos-ink); font: 500 var(--pos-fs-body)/1 var(--pos-font); text-decoration: none; cursor: pointer;
           transition: background-color 120ms ease, transform 120ms var(--pos-ease-out); }
  button:active { transform: scale(.98); }
  button:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
  button:disabled { opacity: .4; cursor: not-allowed; }
  button:disabled:active { transform: none; }
  .primary { background: var(--pos-accent); border-color: var(--pos-accent); color: var(--pos-on-accent); }
  button[data-act^="del"] { color: var(--pos-err); }
  @media (hover: hover) and (pointer: fine) {
    button:hover { background: var(--pos-surface); }
    .primary:hover { background: var(--pos-accent-strong); border-color: var(--pos-accent-strong); }
    button[data-act^="del"]:hover { background: var(--pos-err-tint); }
    button:disabled:hover { background: var(--pos-paper); }
    .step-name .name-input:hover:not(:focus) { border-color: var(--pos-field-border); }
    .graph-view g.node:hover > :is(polygon, ellipse, path, polyline) { stroke: var(--pos-accent); }
    .graph-view g.edge:hover path { stroke-width: 2; }
  }

  /* carte du graphe : message, légende et graphe ; onglet YAML */
  .card { border: 1px solid var(--pos-line); border-radius: var(--pos-radius-control); background: var(--pos-paper); }
  .card-head { display: flex; align-items: center; gap: var(--pos-s3); padding: var(--pos-s2) var(--pos-s4); border-bottom: 1px solid var(--pos-line); font-size: var(--pos-fs-sm); color: var(--pos-muted); }
  .card-head button { min-height: 28px; padding: 0 var(--pos-s3); }
  .notice { display: flex; align-items: center; gap: var(--pos-s3); padding: var(--pos-s3) var(--pos-s4); border-radius: var(--pos-radius-control); border-left: 3px solid var(--pos-accent); background: var(--pos-surface); }
  .notice.err { border-left-color: var(--pos-err); background: var(--pos-err-tint); }
  .notice button { flex: none; margin-left: auto; min-height: 32px; }
  .legend { padding: var(--pos-s2) var(--pos-s4); }
  .legend summary { cursor: pointer; font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-muted); }
  .legend-body { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s1) var(--pos-s4); margin-top: var(--pos-s2); }
  /* Le DOT de workflow-graph.ts ne porte que des classes ; ces règles l'emportent sur les attributs que Graphviz écrit par défaut.
     L'ordre compte : terminal, puis initiale, puis état dans le run, puis sélection. */
  svg g.node > :is(polygon, ellipse, path) { fill: var(--pos-paper); stroke: var(--pos-line-strong); }
  svg g.node text { fill: var(--pos-ink); }
  svg g.node-terminal-ok > :is(polygon, ellipse, path) { stroke: var(--pos-ok); }
  svg g.node-terminal-err > :is(polygon, ellipse, path) { stroke: var(--pos-err); }
  svg g.node-initial > :is(polygon, ellipse, path) { stroke: var(--pos-accent); }
  svg g.node-ok > :is(polygon, ellipse, path) { stroke: var(--pos-ok); }
  svg g.node-err > :is(polygon, ellipse, path) { stroke: var(--pos-err); }
  svg g.node-running > :is(polygon, ellipse, path) { stroke: var(--pos-accent); }
  svg g.node-pending > :is(polygon, ellipse, path) { stroke: var(--pos-muted); }
  svg g.node-unreached text { fill: var(--pos-muted); }
  svg g.node-selected > :is(polygon, ellipse, path) { fill: var(--pos-accent); stroke: var(--pos-accent); }
  svg g.node-selected text { fill: var(--pos-on-accent); }
  svg g.edge > :is(path, polygon) { fill: none; stroke: var(--pos-muted); }
  svg g.edge > polygon { fill: var(--pos-muted); }
  svg g.edge text { fill: var(--pos-muted); }
  svg g.edge-failure > path, svg g.edge-failure > polygon { stroke: var(--pos-err); }
  svg g.edge-failure > polygon { fill: var(--pos-err); }
  svg g.edge-transition > path, svg g.edge-transition > polygon { stroke: var(--pos-accent); }
  svg g.edge-transition > polygon { fill: var(--pos-accent); }
  svg g.edge-link > path, svg g.edge-link > polygon { stroke: var(--pos-line-strong); }
  svg g.edge-link > polygon { fill: var(--pos-line-strong); }
  .graph-view { flex: 1; overflow: auto; padding: var(--pos-s4); }
  .graph-view g.node, .graph-view g.edge { cursor: pointer; }
  .graph-view g.node:focus { outline: none; }
  .graph-view g.node:focus-visible > :is(polygon, ellipse, path, polyline) { stroke: var(--pos-ink); stroke-width: 3px; }
  .dirty { font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-accent); }
  .muted { margin: 0; color: var(--pos-muted); }
  .yaml-card { display: flex; flex-direction: column; min-height: 320px; overflow: hidden; }
  .yaml { flex: 1; margin: 0; padding: var(--pos-s3) var(--pos-s4); border: 0; border-radius: 0; background: var(--pos-surface); font: 400 var(--pos-fs-sm)/1.6 var(--pos-mono); resize: none; }

  /* lecture seule : un badge, un bandeau qui dit ce qu'on regarde, des champs désactivés mais lisibles */
  .badge { padding: 2px var(--pos-s3); border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-ink); }
  .banner { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-accent); border-radius: var(--pos-radius-control); background: var(--pos-surface); }
  .banner p { margin: 0; }
  .banner p + p { margin-top: var(--pos-s1); color: var(--pos-muted); font-size: var(--pos-fs-sm); }
  .ro-fields { margin: 0; padding: 0; border: 0; min-width: 0; }
  .ro-fields button { display: none; }
  .ro-fields input:disabled, .ro-fields select:disabled, .ro-fields textarea:disabled { background: var(--pos-surface); color: var(--pos-ink); opacity: 1; -webkit-text-fill-color: var(--pos-ink); cursor: default; }
  .ro-fields .step-name .name-input:disabled { background: transparent; }
  textarea[readonly] { cursor: default; }
  .waiting { width: 100%; max-width: 720px; margin: 0 auto; padding: var(--pos-s8) var(--pos-s6); }
  .waiting .problem { padding: var(--pos-s3) var(--pos-s4); border-left: 3px solid var(--pos-err); border-radius: var(--pos-radius-control); background: var(--pos-err-tint); }
  .waiting .problem p + p { margin-top: var(--pos-s2); }
  .waiting .links { display: flex; gap: var(--pos-s4); }
  .waiting a { color: var(--pos-accent); font-weight: 500; }

  /* un message apparaît en fondu avec un glissement de 4 px, une seule fois */
  .notice.enter { animation: notice-in 200ms var(--pos-ease-out); }
  @keyframes notice-in { from { opacity: 0; transform: translateY(-4px); } }

  @media (max-width: 900px) {
    :host { height: auto; }
    .columns { grid-template-columns: 1fr; height: auto; }
    .graph-card { min-height: 360px; }
  }
  /* mouvement réduit : plus de déplacement, les fondus et les changements de couleur restent */
  @media (prefers-reduced-motion: reduce) {
    button { transition-property: background-color; }
    button:active { transform: none; }
    @keyframes notice-in { from { opacity: 0; } }
  }
`;
