import { axisBottom, scaleTime, select } from 'd3';
import { type FlameBar, flameOf } from '../domain/flame';
import type { Run } from '../domain/run';
import { h } from './dom';
import { formatDuration, formatTime, STATUS } from './labels';

const SVG = 'http://www.w3.org/2000/svg';
const ROW = 28; // hauteur d'une rangée ; la barre en prend 24, l'écart de 4 px sépare les rangées
const BAR = 24;
const AXIS = 28;
const PAD = 1; // la barre la plus à droite garde son arrondi visible
const CHAR = 7; // largeur estimée d'un caractère à 12 px : jsdom n'a pas de mise en page, l'estimation garde le rendu testable

/** Styles du flamegraph : une seule couleur, l'accent ; l'échec en rouge, avec son glyphe ; ni dégradé ni ombre. */
export const FLAME_STYLE = `
.flame-wrap { margin: 0 0 var(--pos-s2); }
svg.flame { display: block; width: 100%; height: auto; overflow: visible; }
.flame g.bar { cursor: default; outline: none; }
.flame g.bar rect { fill: var(--pos-accent); }
.flame g.bar.failed rect { fill: var(--pos-err); }
.flame g.bar.run rect { fill: var(--pos-accent-strong); }
.flame g.bar text { fill: var(--pos-on-accent); font: 500 12px var(--pos-font); pointer-events: none; }
.flame g.bar:focus-visible rect, .flame g.bar.current rect { stroke: var(--pos-ink); stroke-width: 2px; }
.flame .tick text { fill: var(--pos-muted); font: 400 11px var(--pos-mono); }
.flame .domain, .flame .tick line { stroke: var(--pos-line-strong); }
.flame-detail { min-height: 1.5em; margin: var(--pos-s2) 0 0; color: var(--pos-ink); font: 400 var(--pos-fs-sm)/1.5 var(--pos-mono); }
.untimed, .flame-note { margin: var(--pos-s2) 0 0; color: var(--pos-muted); }
`;

const end = (bar: FlameBar, run: Run): string => (bar.open ? (run.finishedAt === null ? 'en cours' : 'sans fin connue') : formatTime(bar.end));

/** Le texte d'une barre, lu au survol, au focus et par les lecteurs d'écran. */
function describe(bar: FlameBar, run: Run): string {
  const status = STATUS[bar.step.status];
  if (bar.row === 0) { // le statut du run est dans l'en-tête de la page, qui tient compte de sa question
    return `Run ${bar.step.name}, de ${formatTime(bar.start)} à ${end(bar, run)}, ${formatDuration(bar.end.getTime() - bar.start.getTime())}`;
  }
  return `${bar.step.name}, ${status.glyph} ${status.label}, de ${formatTime(bar.start)} à ${end(bar, run)}, ${formatDuration(bar.end.getTime() - bar.start.getTime())}`;
}

/**
 * Le flamegraph d'un run, à la largeur `width` : une barre focalisable par étape horodatée sous la barre du run, une ligne de
 * détail mise à jour au survol et au focus, la liste des étapes sans heure, et le tableau des mêmes données.
 * `maxDepth` limite les étapes dessinées à ce niveau d'imbrication.
 */
export function flameGraph(run: Run, now: Date, width: number, { maxDepth }: { maxDepth?: number } = {}): HTMLElement {
  // `maxDepth` keeps the steps down to that level: 1 for the steps of the workflow, without those of its sub-workflows
  const flame = flameOf(maxDepth === undefined ? run : { ...run, steps: run.steps.filter((s) => s.name.split('/').length <= maxDepth) }, now);
  if (flame.bars.length === 0) {
    return h('div', { class: 'flame-wrap' },
      h('p', { class: 'flame-note' }, "Ce run n'a aucune étape avec une heure de début : il n'y a rien à placer sur l'axe du temps. Le journal ci-dessous dit ce que les sources en savent."),
      ...untimed(flame.untimed.map((s) => s.name)));
  }
  const x = scaleTime().domain([flame.start, flame.end]).range([PAD, width - PAD]);
  const height = flame.rows * ROW + AXIS;
  const detail = h('p', { class: 'flame-detail', 'aria-live': 'polite' }, 'Survolez une barre ou parcourez-les au clavier (Tab) pour lire le détail d\'une étape.');
  const runBar: FlameBar = { step: { name: run.workflow, status: 'completed', startedAt: run.startedAt, finishedAt: run.finishedAt }, depth: 0, row: 0, start: run.startedAt, end: run.finishedAt ?? now, open: run.finishedAt === null };
  const svg = document.createElementNS(SVG, 'svg');
  const root = select(svg)
    .attr('class', 'flame')
    .attr('viewBox', `0 0 ${width} ${height}`)
    .attr('width', width)
    .attr('height', height)
    .attr('role', 'group')
    .attr('aria-labelledby', 'flame-svg-title flame-svg-desc');
  root.append('title').attr('id', 'flame-svg-title').text(`Flamegraph du run ${run.workflow}`);
  const levels = Math.max(...flame.bars.map((b) => b.depth));
  root.append('desc').attr('id', 'flame-svg-desc').text(
    `Axe horizontal : le temps du run, de ${formatTime(flame.start)} à ${formatTime(flame.end)}. Première rangée : le run ; dessous, ses ${flame.bars.length} étapes horodatées, ` +
    `une barre par exécution, de la largeur de sa durée${levels > 1 ? ' ; les étapes d\'un sous-workflow une rangée plus bas' : ''}. ` +
    'Le tableau qui suit le diagramme donne les mêmes données.',
  );
  const bars = root.selectAll<SVGGElement, FlameBar>('g.bar')
    .data([runBar, ...flame.bars])
    .join('g')
    .attr('class', (b) => `bar ${b.row === 0 ? 'run' : ''} ${b.step.status === 'failed' && b.row > 0 ? 'failed' : ''}`.replace(/\s+/g, ' ').trim())
    .attr('data-name', (b) => b.step.name)
    .attr('data-key', (b) => `bar:${b.step.name}:${b.start.getTime()}`)
    .attr('tabindex', '0')
    .attr('role', 'img')
    .attr('aria-label', (b) => describe(b, run));
  bars.append('title').text((b) => describe(b, run));
  // 2 px de fond entre deux barres voisines d'une rangée
  const w = (b: FlameBar): number => Math.max(2, x(b.end) - x(b.start) - 2);
  bars.append('rect')
    .attr('x', (b) => x(b.start))
    .attr('y', (b) => b.row * ROW)
    .attr('width', w)
    .attr('height', BAR)
    .attr('rx', 4);
  bars.filter((b) => (label(b).length * CHAR) + 12 <= w(b))
    .append('text')
    .attr('x', (b) => x(b.start) + 6)
    .attr('y', (b) => b.row * ROW + BAR / 2)
    .attr('dy', '0.35em')
    .text(label);
  bars.on('mouseenter focus', function (this: SVGGElement, _e: Event, b: FlameBar) {
    svg.querySelectorAll('g.bar.current').forEach((n) => n.classList.remove('current'));
    this.classList.add('current');
    detail.textContent = describe(b, run);
  });
  root.append('g')
    .attr('transform', `translate(0 ${flame.rows * ROW + 2})`)
    .attr('aria-hidden', 'true')
        // les heures s'écrivent à la seconde : pas plus de graduations que de secondes, sinon deux graduations portent la même heure
    .call(axisBottom(x).ticks(Math.max(1, Math.min(Math.floor(width / 110), Math.floor((flame.end.getTime() - flame.start.getTime()) / 1000)))).tickFormat((d) => formatTime(d as Date)));

  return h('div', { class: 'flame-wrap' }, svg as unknown as HTMLElement, detail, ...untimed(flame.untimed.map((s) => s.name)), table(flame.bars, run));
}

const label = (b: FlameBar): string => (b.row === 0 ? b.step.name : `${STATUS[b.step.status].glyph} ${b.step.name}`);

function untimed(names: readonly string[]): HTMLElement[] {
  return names.length === 0 ? [] : [h('p', { class: 'untimed' }, `Sans heure de début, donc absentes du diagramme : ${names.join(', ')}.`)];
}

function table(bars: readonly FlameBar[], run: Run): HTMLElement {
  const cell = (text: string): HTMLElement => h('td', {}, text);
  return h('details', { class: 'alt' },
    h('summary', {}, 'Voir les données du flamegraph en tableau'),
    h('div', { class: 'table-scroll' }, h('table', { class: 'flame-table' },
      h('caption', { class: 'sr-only' }, 'Étapes du run, dans leur ordre de début'),
      h('thead', {}, h('tr', {}, ...['Étape', 'Niveau', 'Statut', 'Début', 'Fin', 'Durée'].map((t) => h('th', { scope: 'col' }, t)))),
      h('tbody', {}, ...bars.map((b) => h('tr', {},
        cell(b.step.name), cell(b.depth === 1 ? 'workflow' : `sous-workflow (${b.depth - 1})`), cell(`${STATUS[b.step.status].glyph} ${STATUS[b.step.status].label}`),
        cell(formatTime(b.start)), cell(end(b, run)), cell(formatDuration(b.end.getTime() - b.start.getTime()))))))));
}
