import { debounceTime, map, type Observable, of, startWith, Subject, switchMap } from 'rxjs';
import { journalOf } from '../domain/journal';
import { durationMs, withRequests } from '../domain/run';
import type { FollowedRun, View } from '../application/usecases';
import { BASE_STYLE, h, statusBadge } from './dom';
import { FLAME_STYLE, flameGraph } from './flame-graph';
import { formatDuration, formatTime, runHref, runStatus } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { problem } from './problem';
import { ReactiveElement } from './reactive-element';
import { JOURNAL_STYLE, journalList } from './run-journal';
import { services } from './services';

type State = View<FollowedRun> | { readonly kind: 'idle' };

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}${JOURNAL_STYLE}${FLAME_STYLE}
.facts { display: flex; flex-wrap: wrap; gap: var(--pos-s2) var(--pos-s4); margin: 0 0 var(--pos-s3); color: var(--pos-muted); }
.links { display: flex; flex-wrap: wrap; gap: var(--pos-s4); margin: var(--pos-s3) 0 0; }
`);

// ponytail: fixed drawing width, the SVG scales to its card by its viewBox; measure the card if the labels read too small.
const FLAME_WIDTH = 480;

/** Steps that ended, failed ones included. */
const ended = (status: string): boolean => status !== 'pending' && status !== 'running';

/**
 * <nexus-run-summary run-id="…"> : the summary of the chosen run. It waits for 150 ms of a stable `run-id` before it
 * follows the run, so that browsing the list with the arrows opens a single subscription.
 */
export class RunSummaryElement extends ReactiveElement<State> {
  static observedAttributes = ['run-id'];
  static override sheets = [POSITRONIC_SHEET, SHEET];

  private readonly ids = new Subject<void>();
  private readonly card = h('section', { class: 'pos-card', 'aria-label': 'Résumé du run' });

  attributeChangedCallback(): void {
    this.ids.next();
  }

  protected override mount(): void {
    this.root.append(this.card);
  }

  protected state$(): Observable<State> {
    return this.ids.pipe(
      startWith(undefined),
      map(() => this.getAttribute('run-id')),
      debounceTime(150),
      switchMap((id) => (id === null || id === '' ? of<State>({ kind: 'idle' }) : services().followRun.execute(id))),
    );
  }

  protected render(state: State): void {
    this.card.replaceChildren(...this.body(state));
  }

  private body(state: State): HTMLElement[] {
    switch (state.kind) {
      case 'idle':
        return [h('div', { class: 'empty', role: 'status' }, h('p', { class: 'empty-title' }, 'Aucun run choisi'), h('p', {}, 'Choisissez une ligne du tableau pour voir son résumé.'))];
      case 'loading':
        return [h('div', { role: 'status', 'aria-busy': 'true' }, h('p', { class: 'sr-only' }, 'Chargement du run…'), h('span', { class: 'skeleton-bar w-title', 'aria-hidden': 'true' }), h('span', { class: 'skeleton-bar w-chart', 'aria-hidden': 'true' }))];
      case 'failed':
        return [problem('Le run', state.reason, () => this.restart())];
    }
    const { run, requests } = state.value;
    const now = services().clock.now();
    const failed = run.steps.filter((s) => s.status === 'failed').length;
    return [
      h('header', { class: 'pos-card-header' },
        h('h2', {}, `${run.workflow}${run.project === null ? '' : ` (${run.project})`}`),
        // the shown status of a run accounts for its question, as in the list
        statusBadge(runStatus(withRequests([run], requests)[0] ?? run))),
      h('p', { class: 'facts' },
        h('span', {}, formatDuration(durationMs(run, now))),
        h('span', {}, `${run.steps.filter((s) => ended(s.status)).length} / ${run.steps.length} étapes`),
        ...(failed === 0 ? [] : [h('span', {}, `${failed} en échec`)]),
        h('span', {}, `début ${formatTime(run.startedAt)}`)),
      flameGraph(run, now, FLAME_WIDTH, { maxDepth: 1 }),
      journalList(run, journalOf(run, requests, now).slice(-3)),
      h('p', { class: 'links' },
        h('a', { href: runHref(run.id) }, 'Ouvrir la page du run'),
        ...(run.workflowReadable ? [h('a', { href: `editor?run=${encodeURIComponent(run.id)}` }, 'Voir le workflow')] : [])),
    ];
  }
}
