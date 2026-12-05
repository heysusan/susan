import { select } from 'd3';
import type { Run } from '../domain/run';
import { type Lifeline, type SequenceMessage, sequenceOf } from '../domain/sequence';
import type { Workflow } from '../domain/workflow';
import type { AgentRequest } from '../domain/agent-request';
import { h } from './dom';
import { formatDuration, formatTime, runHref, STATUS } from './labels';

const SVG = 'http://www.w3.org/2000/svg';
const TIME = 88; // colonne des heures
const HEAD = 44; // en-tête des lignes de vie
const ROW = 40;
const MIN_WIDTH = 640; // en dessous, le diagramme défile dans son cadre, la page non
const CHAR = 6.6; // largeur estimée d'un caractère à 12 px

const KIND: Record<Lifeline['kind'], string> = {
  person: 'Personne', awf: 'awf', agent: 'Agent', shell: 'Shell', script: 'Script', service: 'Service', operation: 'Plugin', workflow: 'Sous-workflow', steps: 'Étapes',
};

/** Le nom d'une ligne de vie : son genre, puis le nom que la définition donne. */
export function lifelineName(l: Lifeline): string {
  if (l.kind === 'steps') {
    return l.name.charAt(0).toUpperCase() + l.name.slice(1);
  }
  return l.kind === 'person' || l.kind === 'awf' || l.kind === 'shell' ? KIND[l.kind] : `${KIND[l.kind]} ${l.name}`;
}

/** Styles du diagramme de séquence : filets neutres, flèches à l'encre, aucune couleur porteuse de sens. */
export const SEQUENCE_STYLE = `
.sequence-wrap { overflow-x: auto; }
svg.sequence { display: block; max-width: none; }
.sequence .actor rect { fill: var(--pos-surface); stroke: var(--pos-line-strong); }
.sequence .actor text { fill: var(--pos-ink); font: 600 12px var(--pos-font); }
.sequence .lifeline { stroke: var(--pos-line-strong); stroke-dasharray: 4 4; }
.sequence g.message { outline: none; }
.sequence g.message line, .sequence g.message path { stroke: var(--pos-ink); stroke-width: 1.5px; fill: none; }
.sequence g.message circle { fill: var(--pos-ink); }
.sequence g.message text.label { fill: var(--pos-ink); font: 400 12px var(--pos-font); }
.sequence g.message text.time { fill: var(--pos-muted); font: 400 11px var(--pos-mono); }
.sequence g.message rect.hit { fill: transparent; }
.sequence g.message:focus-visible rect.hit, .sequence g.message.current rect.hit { fill: var(--pos-accent-tint); stroke: var(--pos-accent); }
.sequence g.message-return line { stroke-dasharray: 5 3; }
.sequence #arrow path { fill: var(--pos-ink); stroke: none; }
.sequence-note { margin: var(--pos-s2) 0 0; color: var(--pos-muted); }
.sequence-detail { min-height: 1.5em; margin: var(--pos-s2) 0 0; font: 400 var(--pos-fs-sm)/1.5 var(--pos-mono); }
.sequence-list { margin: var(--pos-s2) 0 0; padding-left: var(--pos-s6); color: var(--pos-ink); }
.sequence-list li { padding: 2px 0; }
`;

/** Le libellé d'un message, sans heure. */
export function messageLabel(m: SequenceMessage): string {
  switch (m.kind) {
    case 'start':
      return m.resumes === undefined ? 'Démarrage du run' : `Reprise du run ${m.resumes.run} à l'étape ${m.resumes.from}`;
    case 'call':
      return m.step.name;
    case 'return': {
      const s = m.step;
      const status = STATUS[s.status];
      const duration = s.startedAt !== null && s.finishedAt !== null ? `, ${formatDuration(s.finishedAt.getTime() - s.startedAt.getTime())}` : '';
      return `${status.glyph} ${s.name} : ${status.label.toLowerCase()}${duration}${m.next === null ? '' : ` → ${m.next}`}`;
    }
    case 'question':
      return `Question : « ${m.request.question} »`;
    case 'end':
      return m.run.exitCode == null ? `Fin du run : ${STATUS[m.run.status].label.toLowerCase()}` : `Fin d'awf run, code de sortie ${m.run.exitCode}`;
    case 'answer':
      return `Réponse : ${m.request.response ?? ''}`;
    case 'resume':
      return `Reprise dans le run ${m.run}${m.step === null ? '' : ` à l'étape ${m.step}`}`;
  }
}

const when = (m: SequenceMessage): string => (m.at === null ? '–' : formatTime(m.at));

/**
 * Le diagramme de séquence d'un run : les acteurs de son workflow en lignes de vie, ses étapes en messages, dans l'ordre
 * des faits et sans échelle de temps (une question et sa réponse n'ont pas d'heure connue, une échelle les placerait à une
 * heure inventée). L'heure, ou un tiret, est dans la colonne de gauche. `workflow` vaut `null` quand la définition ne se lit pas.
 */
export function sequenceDiagram(run: Run, requests: readonly AgentRequest[], workflow: Workflow | null, width: number): HTMLElement {
  const seq = sequenceOf(run, requests, workflow);
  const { lifelines, messages } = seq;
  const names = new Map(lifelines.map((l) => [l.id, lifelineName(l)]));
  const sentence = (m: SequenceMessage): string => `${when(m)} · ${names.get(m.from)} → ${names.get(m.to)} : ${messageLabel(m)}`;
  const w = Math.max(MIN_WIDTH, width, TIME + lifelines.length * 130);
  const lane = (w - TIME) / lifelines.length;
  const index = new Map(lifelines.map((l, i) => [l.id, i]));
  const xOf = (id: string): number => TIME + lane * ((index.get(id) ?? 0) + 0.5);
  const box = Math.min(lane - 12, 160);
  const height = HEAD + messages.length * ROW + 12;
  const detail = h('p', { class: 'sequence-detail', 'aria-live': 'polite' }, 'Survolez un message ou parcourez-les au clavier (Tab) pour lire son texte entier.');

  const svg = document.createElementNS(SVG, 'svg');
  const root = select(svg).attr('class', 'sequence').attr('width', w).attr('height', height).attr('viewBox', `0 0 ${w} ${height}`)
    .attr('role', 'group').attr('aria-labelledby', 'sequence-svg-title sequence-svg-desc');
  root.append('title').attr('id', 'sequence-svg-title').text(`Diagramme de séquence du run ${run.workflow}`);
  root.append('desc').attr('id', 'sequence-svg-desc').text(
    `Lignes de vie : ${lifelines.map(lifelineName).join(', ')}. ${messages.length} messages, dans l'ordre où ils se sont produits : awf appelle l'acteur de ` +
    "chaque étape et en reçoit le résultat. Chaque message porte son heure, ou un tiret quand aucune source ne la donne. La liste qui suit le diagramme donne les mêmes messages.",
  );
  root.append('defs').append('marker').attr('id', 'arrow').attr('viewBox', '0 0 10 10').attr('refX', 9).attr('refY', 5)
    .attr('markerWidth', 8).attr('markerHeight', 8).attr('orient', 'auto-start-reverse')
    .append('path').attr('d', 'M0,0 L10,5 L0,10 z');

  const fit = (text: string, room: number): string => {
    const max = Math.max(4, Math.floor(room / CHAR));
    return text.length <= max ? text : `${text.slice(0, max - 1)}…`;
  };
  const actors = root.selectAll<SVGGElement, Lifeline>('g.actor').data(lifelines).join('g').attr('class', (l) => `actor actor-${l.kind}`).attr('aria-hidden', 'true');
  actors.append('title').text((l) => (l.detail === undefined ? lifelineName(l) : `${lifelineName(l)} (${l.detail})`));
  actors.append('line').attr('class', 'lifeline').attr('x1', (l) => xOf(l.id)).attr('x2', (l) => xOf(l.id)).attr('y1', HEAD - 8).attr('y2', height);
  actors.append('rect').attr('x', (l) => xOf(l.id) - box / 2).attr('y', 4).attr('width', box).attr('height', 28).attr('rx', 6);
  actors.append('text').attr('x', (l) => xOf(l.id)).attr('y', 18).attr('dy', '0.35em').attr('text-anchor', 'middle').text((l) => fit(lifelineName(l), box - 12));

  messages.forEach((m, i) => {
    const y = HEAD + i * ROW + 26;
    const to = xOf(m.to);
    const from = xOf(m.from);
    const g = select(svg).append('g').attr('class', `message message-${m.kind}`).attr('tabindex', '0').attr('role', 'img').attr('aria-label', sentence(m)).attr('data-key', `message:${i}`);
    g.append('rect').attr('class', 'hit').attr('x', 0).attr('y', y - 22).attr('width', w).attr('height', ROW - 4).attr('rx', 4);
    g.append('title').text(sentence(m));
    g.append('text').attr('class', 'time').attr('x', 8).attr('y', y).attr('dy', '0.35em').text(when(m));
    let room: number;
    let lx: number;
    if (m.from === m.to) { // message à soi-même : une boucle à droite de la ligne de vie
      g.append('path').attr('d', `M${to},${y - 6} h28 v12 h-26`).attr('marker-end', 'url(#arrow)');
      room = Math.max(lane - 40, w - to - 40);
      lx = to + 34;
    } else {
      g.append('line').attr('x1', from).attr('x2', to + (to > from ? -2 : 2)).attr('y1', y).attr('y2', y).attr('marker-end', 'url(#arrow)');
      room = Math.abs(to - from) - 8;
      lx = Math.min(from, to) + 4;
    }
    g.append('text').attr('class', 'label').attr('x', lx).attr('y', y - 7).text(fit(messageLabel(m), room));
    g.on('mouseenter focus', function (this: SVGGElement) {
      svg.querySelectorAll('g.message.current').forEach((n) => n.classList.remove('current'));
      this.classList.add('current');
      detail.textContent = sentence(m);
    });
  });

  const notes: HTMLElement[] = [];
  if (!seq.definitionKnown) {
    notes.push(h('p', { class: 'sequence-note' }, "La définition du workflow ne se lit pas ici : les étapes sont dessinées sans leurs acteurs, sur une seule ligne de vie « Étapes »."));
  }
  if (seq.unreached.length > 0) {
    notes.push(h('p', { class: 'sequence-note' }, `Étapes de la définition que ce run n'a pas atteintes, non dessinées : ${seq.unreached.join(', ')}.`));
  }
  return h('div', {},
    h('div', { class: 'sequence-wrap' }, svg as unknown as HTMLElement),
    detail,
    ...notes,
    h('details', { class: 'alt' }, h('summary', {}, 'Voir les messages en liste'),
      h('ol', { class: 'sequence-list' }, ...messages.map((m) => h('li', {}, sentence(m), ...links(m))))));
}

/** Le lien vers l'autre run d'une reprise : celui qui reprend, ou celui qui est repris. */
function links(m: SequenceMessage): (string | HTMLElement)[] {
  if (m.kind === 'resume') {
    return [' · ', h('a', { class: 'link', href: runHref(m.run) }, 'Page du run de reprise')];
  }
  if (m.kind === 'start' && m.resumes !== undefined) {
    return [' · ', h('a', { class: 'link', href: runHref(m.resumes.run) }, 'Page du run suspendu')];
  }
  return [];
}
