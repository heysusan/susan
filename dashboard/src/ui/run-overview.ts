import { combineLatest, map, type Observable } from 'rxjs';
import type { ConnectionState } from '../application/ports';
import type { AgentRequest } from '../domain/agent-request';
import { type HourSlot, hourlyActivity } from '../domain/activity';
import { type RunCard, runCard } from '../domain/run-classification';
import { type Topic, type TopicReason, triage } from '../domain/triage';
import type { ShownRuns, View } from '../application/usecases';
import { BASE_STYLE, h, keyed } from './dom';
import { formatDuration } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { problem } from './problem';
import { ReactiveElement } from './reactive-element';
import { requestsBoard } from './requests-services';
import { realtime, services } from './services';

/** Le glyphe double la couleur, comme pour les statuts. */
const REASON: Record<TopicReason, { glyph: string; label: string }> = {
  'step-failed': { glyph: '✕', label: 'Étape en échec, run encore en cours' },
  failed: { glyph: '✕', label: 'Run en échec' },
  lost: { glyph: '?', label: 'Run perdu' },
  slow: { glyph: '◷', label: "Plus long que d'habitude" },
};

/** Constant inline pictograms of the stat cards, without external data. */
const svg = (d: string): string =>
  `<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false"><path d="${d}"/></svg>`;
const STATS: readonly { card: RunCard; label: string; icon: string }[] = [
  { card: 'running', label: 'En cours', icon: svg('M8 5v14l11-7z') },
  { card: 'request', label: 'Attendent votre réponse', icon: svg('M21 12a8 8 0 0 1-11.6 7.1L4 20l1-4.6A8 8 0 1 1 21 12z') },
  { card: 'failed', label: 'En échec, 24 h', icon: svg('M6 6l12 12M18 6L6 18') },
  { card: 'done', label: 'Terminés, 24 h', icon: svg('M5 12l5 5L19 7') },
];

interface Overview {
  readonly view: View<ShownRuns>;
  readonly requests: View<readonly AgentRequest[]>;
  readonly connection: ConnectionState;
}

/** The nodes of a stat card that `render` updates in place. */
interface StatNodes {
  readonly card: RunCard;
  readonly box: HTMLElement;
  readonly figure: HTMLElement;
  readonly stale: HTMLElement;
  readonly label: HTMLElement;
  readonly scope: HTMLElement;
}

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}
.pos-stats { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: var(--pos-s4); margin: 0 0 var(--pos-s4); }
.pos-stat p { margin: 0; }
.pos-stat .figure { font-size: var(--pos-fs-xl); font-weight: 600; color: var(--pos-ink); }
.pos-stat .label { color: var(--pos-muted); }
.pos-stat .scope { font-size: var(--pos-fs-sm); color: var(--pos-muted); }
.cards { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: var(--pos-s4); }
.calm { color: var(--pos-ok); font-weight: 500; }
.requests-line { display: block; padding: var(--pos-s3); color: var(--pos-accent); font-weight: 500; }
.topics { margin: 0; padding: 0; list-style: none; border-top: 1px solid var(--pos-line); color: var(--pos-ink); }
.topics li { padding: 0; border-bottom: 1px solid var(--pos-line); }
.topic { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 0 var(--pos-s4); width: 100%; min-height: 52px; padding: var(--pos-s3); border: 0; background: none; text-align: left; color: inherit;
         transition: background-color 120ms ease, transform var(--pos-dur-press) var(--pos-ease-out); }
.topic:active { transform: scale(0.99); }
.topic[aria-current="true"] { background: var(--pos-accent-tint); }
.topic .what { font-weight: 600; }
.topic .why { color: var(--pos-err); font-weight: 500; }
.topic .why.slow { color: var(--pos-muted); }
.topic .age { grid-row: 1 / 3; grid-column: 2; align-self: center; color: var(--pos-muted); font-size: var(--pos-fs-sm); white-space: nowrap; }
.activity .note { margin: 0 0 var(--pos-s3); }
.activity svg { display: block; width: 100%; height: 80px; }
.activity .started { fill: var(--pos-accent); }
.activity .failed { fill: var(--pos-err); }
@media (hover: hover) and (pointer: fine) { .topic:hover { background: var(--pos-surface); } .topic[aria-current="true"]:hover { background: var(--pos-accent-tint); } }
@media (prefers-reduced-motion: reduce) { .topic { transition-property: background-color; } .topic:active { transform: none; } }
`);

const SVG_NS = 'http://www.w3.org/2000/svg';
const BAR_WIDTH = 8;
const BAR_STEP = 10;
const CHART_HEIGHT = 60;

/** Shows `node` with `text`, or hides it and empties it, so that a hidden line leaves no text in the root. */
function showText(node: HTMLElement, text: string | null): void {
  node.hidden = text === null;
  node.textContent = text ?? '';
}

/** Keeps `node` right after `anchor` when `shown`, and out of the tree otherwise. */
function place(node: HTMLElement, anchor: HTMLElement, shown: boolean): void {
  if (shown && node.previousElementSibling !== anchor) anchor.after(node);
  if (!shown) node.remove();
}

const bar = (cls: string): SVGRectElement => {
  const rect = document.createElementNS(SVG_NS, 'rect');
  rect.setAttribute('class', cls);
  rect.setAttribute('width', String(BAR_WIDTH));
  return rect;
};

/**
 * <nexus-overview> : les cartes de chiffres, la carte des sujets à traiter, le plus urgent d'abord, et la carte
 * d'activité sur 24 heures. Le détail d'un sujet s'ouvre dans la chronologie : l'élément émet `run-selected` ({ runId }).
 */
export class RunOverviewElement extends ReactiveElement<Overview> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private selected: string | null = null;
  /** The kind of view the state slot shows, so that it is replaced only when the kind changes. */
  private shown: View<ShownRuns>['kind'] | null = null;

  private readonly stats: readonly StatNodes[] = STATS.map(({ card, label, icon }) => {
    const box = h('span', { class: 'pos-icon' });
    box.innerHTML = icon;
    return { card, box, figure: h('p', { class: 'figure' }), stale: h('p', { class: 'pos-stale' }, 'peut-être périmé'), label: h('p', { class: 'label' }, label), scope: h('p', { class: 'scope' }) };
  });
  private readonly statsBox = h(
    'div',
    { class: 'pos-stats' },
    ...this.stats.map((s) => h('section', { class: 'pos-card pos-stat' }, s.box, h('div', {}, s.figure, s.label))),
  );

  private readonly stateSlot = h('div');
  private readonly requestsLine = h('a', { class: 'requests-line', href: 'requests' });
  private readonly calm = h('p', { class: 'calm' });
  private readonly topics = h('ul', { class: 'topics', 'aria-label': 'Sujets à traiter' });

  private readonly hours = Array.from({ length: 24 }, () => ({
    started: bar('started'),
    failed: bar('failed'),
    row: h('tr', {}, h('th', { scope: 'row' }), h('td'), h('td')),
  }));
  private readonly activity = h(
    'section',
    { class: 'pos-card activity' },
    h('header', { class: 'pos-card-header' }, h('h2', {}, '24 h')),
    h('p', { class: 'note' }, "Runs démarrés par heure, limités à l'historique renvoyé par l'API."),
  );

  protected override mount(): void {
    const chart = document.createElementNS(SVG_NS, 'svg');
    chart.setAttribute('viewBox', `0 0 ${24 * BAR_STEP} ${CHART_HEIGHT}`);
    chart.setAttribute('preserveAspectRatio', 'none');
    chart.setAttribute('aria-hidden', 'true');
    chart.setAttribute('focusable', 'false');
    this.hours.forEach(({ started, failed }, i) => {
      started.setAttribute('x', String(i * BAR_STEP));
      failed.setAttribute('x', String(i * BAR_STEP));
      chart.append(started, failed);
    });
    this.activity.append(
      chart,
      h(
        'table',
        { class: 'sr-only' },
        h('caption', {}, 'Runs démarrés et en échec par heure, sur 24 heures'),
        h('thead', {}, h('tr', {}, h('th', { scope: 'col' }, 'Heure'), h('th', { scope: 'col' }, 'Démarrés'), h('th', { scope: 'col' }, 'En échec'))),
        h('tbody', {}, ...this.hours.map((hr) => hr.row)),
      ),
    );
    this.root.append(
      this.statsBox,
      h(
        'div',
        { class: 'cards' },
        h(
          'section',
          { class: 'pos-card', 'aria-label': 'À traiter' },
          h('header', { class: 'pos-card-header' }, h('h2', {}, 'À traiter')),
          this.stateSlot,
          this.requestsLine,
          this.calm,
          this.topics,
        ),
        this.activity,
      ),
    );
  }

  protected state$(): Observable<Overview> {
    return combineLatest([services().showRuns.execute(), requestsBoard().state$(), realtime().connection()]).pipe(
      map(([view, requests, connection]) => ({ view, requests, connection })),
    );
  }

  protected render({ view, requests, connection }: Overview): void {
    if (view.kind !== this.shown) {
      this.shown = view.kind;
      this.stateSlot.replaceChildren(
        ...(view.kind === 'loading'
          ? [h('div', { role: 'status', 'aria-busy': 'true' }, h('p', { class: 'sr-only' }, 'Chargement du résumé…'), h('span', { class: 'skeleton-bar w-title', 'aria-hidden': 'true' }))]
          : view.kind === 'failed'
            ? [problem('Le résumé', view.reason, () => this.restart())]
            : []),
      );
    }
    const ready = view.kind === 'ready';
    this.statsBox.hidden = !ready;
    this.activity.hidden = !ready;
    const runs = ready ? view.value.runs : [];
    const now = services().clock.now();
    if (ready) {
      this.renderStats(view.value, requests, connection === 'connected', now);
      this.renderActivity(hourlyActivity(runs, now));
    }

    const open = requests.kind === 'ready' ? requests.value.length : 0;
    const topics = ready ? triage(runs, now) : [];
    showText(this.requestsLine, ready && open > 0 ? (open > 1 ? `${open} demandes attendent votre réponse` : '1 demande attend votre réponse') : null);
    showText(this.calm, ready && open === 0 && topics.length === 0 ? '✓ Rien à traiter' : null);
    this.topics.hidden = topics.length === 0;
    keyed(
      this.topics,
      topics,
      (t) => t.run.id,
      () => this.createTopic(),
      (node, t) => this.updateTopic(node, t, now),
    );
  }

  /** The four stat cards (design.md, « Les chiffres de l'accueil »). */
  private renderStats({ runs, total }: ShownRuns, requests: View<readonly AgentRequest[]>, live: boolean, now: Date): void {
    const cards = runs.map((r) => runCard(r, now));
    const truncated = total > runs.length;
    for (const s of this.stats) {
      const fromRuns = s.card !== 'request';
      const count = fromRuns ? cards.filter((c) => c === s.card).length : requests.kind === 'ready' ? requests.value.length : null;
      s.figure.textContent = count === null ? '–' : String(count);
      if (s.card === 'failed' && count !== null && count > 0) s.box.setAttribute('data-tone', 'alert');
      else s.box.removeAttribute('data-tone');
      place(s.stale, s.figure, !live);
      s.scope.textContent = `sur les ${runs.length} derniers runs`;
      place(s.scope, s.label, fromRuns && truncated);
    }
  }

  private renderActivity(slots: readonly HourSlot[]): void {
    const peak = Math.max(1, ...slots.map((s) => s.started));
    slots.forEach((slot, i) => {
      const { started, failed, row } = this.hours[i]!;
      const height = (n: number): number => (n / peak) * CHART_HEIGHT;
      started.setAttribute('y', String(CHART_HEIGHT - height(slot.started)));
      started.setAttribute('height', String(height(slot.started)));
      failed.setAttribute('y', String(CHART_HEIGHT - height(slot.failed)));
      failed.setAttribute('height', String(height(slot.failed)));
      const [hour, startedCell, failedCell] = row.children;
      hour!.textContent = `${slot.hour} h`;
      startedCell!.textContent = String(slot.started);
      failedCell!.textContent = String(slot.failed);
    });
  }

  private createTopic(): HTMLElement {
    const button = h('button', { class: 'topic', type: 'button' }, h('span', { class: 'what' }), h('span', { class: 'why' }), h('span', { class: 'age' }));
    const li = h('li', {}, button);
    button.addEventListener('click', () => {
      const runId = li.dataset['key']!;
      this.selected = runId;
      this.emit('run-selected', { runId });
      this.topics.querySelectorAll('.topic').forEach((b) => b.setAttribute('aria-current', String(b === button)));
    });
    return li;
  }

  private updateTopic(node: Element, { run, reason, step }: Topic, now: Date): void {
    const label = REASON[reason];
    const button = node.firstElementChild!;
    const [what, why, age] = button.children;
    button.setAttribute('aria-current', String(run.id === this.selected));
    what!.textContent = `${run.workflow}${run.project === null ? '' : ` (${run.project})`}`;
    why!.className = `why ${reason}`;
    why!.textContent = `${label.glyph} ${label.label}${step === null ? '' : ` : ${step}`}`;
    age!.textContent = `il y a ${formatDuration(now.getTime() - run.startedAt.getTime())}`;
  }
}
