import type { StepStatus } from '../domain/run';
import { isLoop, list, stepNames, text, transitionsOf, typeOf, type Step, type Workflow } from '../domain/workflow';

/** L'état d'une étape dans un run, par nom d'étape : il se superpose au graphe d'un workflow consulté en lecture seule. */
export type StepStates = Readonly<Record<string, StepStatus>>;

const GLYPH: Record<StepStatus, string> = { pending: '○', running: '▶', completed: '✓', failed: '✕', unknown: '~' };

/**
 * Le DOT ne porte aucune couleur : chaque nœud et chaque flèche reçoit des classes que Graphviz recopie dans le SVG,
 * et la feuille de l'éditeur (workflow-editor-style.ts) les colore avec les jetons Positronic.
 */
export const EDGE = {
  // A named Graphviz color, as a fallback without the sheet; the sheet overrides it with --pos-muted.
  success: 'color=gray,penwidth=1.2,class="edge"',
  failure: 'style=dashed,penwidth=1.2,class="edge edge-failure"',
  transition: 'style=dashed,penwidth=1.2,class="edge edge-transition"',
  link: 'style=dotted,penwidth=1.2,class="edge edge-link"',
} as const;

const quote = (s: string): string => JSON.stringify(s);

const RUN_CLASS: Record<StepStatus, string> = { pending: 'node-pending', running: 'node-running', completed: 'node-ok', failed: 'node-err', unknown: 'node-pending' };

/** La forme dit le type d'étape ; les classes disent son rôle (initiale, sélectionnée, terminal) et, dans un run, ce qu'elle est devenue. */
export function nodeAttrs(type: string, status?: string, initial = false, selected = false, run?: StepStatus | 'not-reached'): string {
  const shape =
    type === 'terminal' ? (status === 'failure' ? 'doubleoval' : 'oval')
    : type === 'parallel' ? 'diamond'
    : type === 'for_each' || type === 'while' ? 'hexagon'
    : type === 'operation' ? 'box3d'
    : type === 'call_workflow' ? 'folder'
    : 'box';
  const classes = ['node'];
  if (type === 'terminal') {
    classes.push(status === 'failure' ? 'node-terminal-err' : 'node-terminal-ok');
  }
  if (initial) {
    classes.push('node-initial');
  }
  // Une étape que le run n'a pas atteinte s'efface.
  if (run !== undefined) {
    classes.push(run === 'not-reached' ? 'node-unreached' : RUN_CLASS[run]);
  }
  if (selected) {
    classes.push('node-selected');
  }
  const ran = run !== undefined && run !== 'not-reached';
  return `shape=${shape},style="${type === 'agent' ? 'filled,rounded' : 'filled'}",class="${classes.join(' ')}",penwidth=${selected || initial || ran ? 2 : 1}`;
}

function edges(name: string, step: Step): string[] {
  const out: string[] = [];
  const link = (to: string | undefined, attrs: string, label?: string): void => {
    if (to !== undefined && to !== '') {
      out.push(`${quote(name)} -> ${quote(to)} [${attrs}${label === undefined ? '' : `,label=${quote(label)}`}];`);
    }
  };
  for (const branch of list(step, 'parallel')) {
    link(branch, EDGE.link, 'branche');
  }
  for (const body of isLoop(step) ? list(step, 'body') : []) {
    link(body, EDGE.link, 'corps');
  }
  for (const t of transitionsOf(step)) {
    link(text(t, 'goto'), EDGE.transition, text(t, 'when'));
  }
  link(text(step, 'on_complete'), EDGE.success);
  link(text(step, 'on_success'), EDGE.success);
  link(text(step, 'on_failure'), EDGE.failure);
  return out;
}

/** Le graphe du workflow en DOT. Le nom d'un nœud est le nom de l'étape : le clic sur le SVG s'en sert. */
export function toDot(workflow: Workflow, selected: string, states?: StepStates): string {
  const lines = [
    'digraph{rankdir=TB;bgcolor=transparent;nodesep=0.5;node [fontname=sans,fontsize=12,margin="0.2,0.1"];edge [fontname=sans,fontsize=11,arrowsize=0.7];',
  ];
  for (const name of stepNames(workflow)) {
    const step = workflow.steps[name]!;
    const state = states?.[name];
    // Le nœud garde pour identifiant le nom de l'étape (le clic le lit) ; seule son étiquette porte l'état.
    const label = state === undefined ? '' : `,label=${quote(`${name}  ${GLYPH[state]}`)}`;
    const run = states === undefined || Object.keys(states).length === 0 ? undefined : (state ?? 'not-reached');
    lines.push(`${quote(name)} [${nodeAttrs(typeOf(step), text(step, 'status'), name === workflow.initial, name === selected, run)}${label}];`, ...edges(name, step));
  }
  return `${lines.join('\n')}\n}`;
}

/** Légende : une entrée par forme ou trait, avec les mêmes attributs que `toDot`. */
export function legendDots(): string[] {
  const nodes: [string, string][] = [
    ['étape (step)', nodeAttrs('step')], ['agent', nodeAttrs('agent')], ['parallel', nodeAttrs('parallel')],
    ['boucle (for_each, while)', nodeAttrs('while')], ['operation', nodeAttrs('operation')], ['call_workflow', nodeAttrs('call_workflow')],
    ['terminal : succès', nodeAttrs('terminal', 'success')], ['terminal : échec', nodeAttrs('terminal', 'failure')],
    ['étape initiale', nodeAttrs('step', undefined, true)], ['étape sélectionnée', nodeAttrs('step', undefined, false, true)],
  ];
  const links: [string, string][] = [
    ['on_success / on_complete', EDGE.success], ['on_failure', EDGE.failure],
    ['transition (si …)', EDGE.transition], ['branche / corps de boucle', EDGE.link],
  ];
  return [
    ...nodes.map(([label, attrs]) => `digraph{node [fontname=sans,fontsize=10,margin="0.15,0.08"];n [label=${quote(label)},${attrs}]}`),
    ...links.map(([label, attrs]) => `digraph{rankdir=LR;nodesep=0.1;node [shape=point,width=0.04];edge [fontname=sans,fontsize=10,minlen=3];a -> b [label=${quote(label)},${attrs}]}`),
  ];
}
