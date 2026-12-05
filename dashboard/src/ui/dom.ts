
export type Child = Node | string;

/** Construit un nœud ; le texte passe toujours par des nœuds texte, jamais par innerHTML. */
export function h<K extends keyof HTMLElementTagNameMap>(
  tag: K,
  attrs: Record<string, string> = {},
  ...children: Child[]
): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs)) {
    el.setAttribute(name, value);
  }
  el.append(...children);
  return el;
}

/** Badge de statut : le glyphe et le texte, la classe CSS donnant la couleur. */
export function statusBadge(view: { glyph: string; label: string; css: string }): HTMLSpanElement {
  return h('span', { class: `pos-status ${view.css}` }, `${view.glyph} ${view.label}`);
}

/** Feuille de style des éléments du tableau de bord : jetons Positronic de positronic.css (tools/DESIGN.md). */
export const BASE_STYLE = `
:host { display: block; font: 400 var(--pos-fs-body)/1.5 var(--pos-font); color: var(--pos-ink); }
* { box-sizing: border-box; }
p { margin: 0; }

/* tableau : un titre, des en-têtes discrets, des lignes séparées par un filet */
table { border-collapse: collapse; width: 100%; }
.table-scroll { overflow-x: auto; }
caption { text-align: left; padding: 0 var(--pos-s3) var(--pos-s3); font-size: var(--pos-fs-lg); font-weight: 600; }
th { text-align: left; padding: var(--pos-s2) var(--pos-s3); border-bottom: 1px solid var(--pos-line); font-size: var(--pos-fs-sm); font-weight: 500; color: var(--pos-muted); }
td { text-align: left; padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); }
tbody tr:last-child td { border-bottom: 0; }
tr[aria-current="true"] td { background: var(--pos-accent-tint); }
tbody tr { cursor: pointer; }

/* statut : glyphe et texte colorés, sans fond ; la couleur ne porte jamais l'information seule */
.pill { font-weight: 500; white-space: nowrap; }
.status-running { color: var(--pos-accent); }
.status-completed { color: var(--pos-ok); }
.status-failed, .status-lost { color: var(--pos-err); }
.status-cancelled, .status-pending, .status-unknown, .status-answered { color: var(--pos-muted); }
.status-waiting { color: var(--pos-accent); }

/* le nom d'un run est un lien ; le bouton de réessai est un bouton secondaire */
button { font: inherit; cursor: pointer; }
button:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.run { display: inline-flex; align-items: center; min-height: 28px; padding: 0; background: none; border: 0; border-radius: 2px; font-weight: 500; color: var(--pos-accent); }
.problem button { min-height: 36px; padding: 0 var(--pos-s4); border: 1px solid var(--pos-line-strong); border-radius: var(--pos-radius-control); background: var(--pos-paper); color: var(--pos-ink);
                  font-weight: 500; transition: background-color 120ms ease, transform 120ms var(--pos-ease-out); }
.problem button:active { transform: scale(.98); }
@media (hover: hover) and (pointer: fine) {
  tbody tr:hover td { background: var(--pos-surface); }
  tbody tr[aria-current="true"]:hover td { background: var(--pos-accent-tint); }
  .run:hover { text-decoration: underline; }
  .problem button:hover { background: var(--pos-surface); }
}

/* messages : un fond neutre et un filet à gauche ; l'erreur prend le rouge */
.problem, .source { padding: var(--pos-s3) var(--pos-s4); border-radius: var(--pos-radius-control); border-left: 3px solid var(--pos-err); background: var(--pos-err-tint); }
.problem p + p { margin-top: var(--pos-s2); }
/* tout va bien : une simple ligne de texte, alignée sur les titres */
.source-ok { padding: 0 var(--pos-s3); border-left: 0; background: none; color: var(--pos-muted); }

/* chronologie */
h2 { margin: 0 0 var(--pos-s4); font-size: var(--pos-fs-lg); font-weight: 600; }
svg { color: var(--pos-ink); max-width: 100%; }
svg .step text { fill: var(--pos-ink); }
svg .tick text { fill: var(--pos-muted); }
/* lien vers le workflow du run */
.workflow-link { margin: 0 0 var(--pos-s4); color: var(--pos-muted); }
.link, .open-page { color: var(--pos-accent); font-weight: 500; text-decoration: none; border-radius: 2px; }
.link:focus-visible, .open-page:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.page-link { margin: 0 0 var(--pos-s4); }
td .open-page { white-space: nowrap; }
@media (hover: hover) and (pointer: fine) { .link:hover, .open-page:hover { text-decoration: underline; } }
/* explication d'un manque (pas de chronologie) : discrète, sans bloc */
.note { margin: 0 0 var(--pos-s4); color: var(--pos-muted); }
ol { margin: var(--pos-s4) 0 0; padding-left: var(--pos-s6); color: var(--pos-muted); }
li { padding: 2px 0; }

/* états vide et chargement */
.empty { padding: var(--pos-s8) var(--pos-s4); text-align: center; color: var(--pos-muted); }
.empty p + p { margin-top: var(--pos-s1); }
.empty-title { font-weight: 600; color: var(--pos-ink); }
code { display: inline-block; margin-top: var(--pos-s2); padding: var(--pos-s1) var(--pos-s3); border-radius: 4px; background: var(--pos-surface); color: var(--pos-ink); font: 400 var(--pos-fs-sm) var(--pos-mono); }
.sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0); white-space: nowrap; border: 0; }
.skeleton-row { display: flex; align-items: center; gap: var(--pos-s4); padding: var(--pos-s3); border-bottom: 1px solid var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards; }
/* le squelette n'apparaît qu'après 300 ms : une liste qui charge plus vite ne clignote pas */
.skeleton-bar { display: block; height: 12px; border-radius: 4px; background: var(--pos-line); animation: skeleton-in 150ms ease 300ms backwards, pulse 1.4s ease-in-out 450ms infinite; }
.w-name { width: 28%; } .w-pill { width: 20%; } .w-time { width: 16%; } .w-title { width: 45%; margin-bottom: var(--pos-s4); } .w-chart { width: 100%; height: 90px; }
@keyframes pulse { 50% { opacity: .5; } }
@keyframes skeleton-in { from { opacity: 0; } }
@media (prefers-reduced-motion: reduce) { .problem button { transition-property: background-color; } .problem button:active { transform: none; } .skeleton-bar { animation: skeleton-in 150ms ease 300ms backwards; } }
`;

/**
 * Accorde les enfants directs de `parent` à `items`, par leur `data-key` : un enfant gardé est mis
 * à jour en place, un enfant absent est créé, un enfant dont la clé a disparu est retiré. Seuls les
 * nœuds mal placés sont déplacés, et un nœud déplacé qui contenait le focus le retrouve.
 */
export function keyed<T>(
  parent: Element,
  items: readonly T[],
  key: (item: T) => string,
  create: (item: T) => Element,
  update: (node: Element, item: T) => void,
): void {
  const wanted = new Set(items.map(key));
  const byKey = new Map<string, Element>();
  for (const child of [...parent.children]) {
    const k = child.getAttribute('data-key');
    if (k === null) continue;
    if (wanted.has(k)) byKey.set(k, child);
    else child.remove();
  }
  // ponytail: une passe à curseur, sans limiter les déplacements ; aucune liste n'est réordonnée.
  let cursor = parent.firstElementChild;
  for (const item of items) {
    const k = key(item);
    let node = byKey.get(k);
    if (node === undefined) {
      node = create(item);
      node.setAttribute('data-key', k);
    }
    update(node, item);
    if (node === cursor) {
      cursor = cursor.nextElementSibling;
      continue;
    }
    const active = (parent.getRootNode() as Document | ShadowRoot).activeElement;
    const refocus = node.isConnected && active !== null && node.contains(active);
    parent.insertBefore(node, cursor);
    if (refocus) (active as HTMLElement).focus();
  }
}
