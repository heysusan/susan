import { combineLatest, map, type Observable, of } from 'rxjs';
import { cancelRun } from '../application/run-control';
import type { RunWorkflowView } from '../application/run-workflow';
import { journalOf } from '../domain/journal';
import { durationMs, withRequests } from '../domain/run';
import type { FollowedRun, View } from '../application/usecases';
import { BASE_STYLE, h } from './dom';
import { CONVERSATION_ICON, FLAMEGRAPH_ICON, JOURNAL_ICON, SEQUENCE_ICON } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { FLAME_STYLE, flameGraph } from './flame-graph';
import { formatDuration, formatTime, runStatus } from './labels';
import { problem } from './problem';
import { ReactiveElement } from './reactive-element';
import { fillJournal, JOURNAL_SHEET } from './run-journal';
import { SEQUENCE_STYLE, sequenceDiagram } from './sequence-diagram';
import { cancelMessage } from './board-messages';
import { runControl, services } from './services';

/** Le run et la définition de son workflow, lue à part : sans elle, le diagramme de séquence montre les étapes seules. */
type State = (View<FollowedRun> & { readonly workflow: RunWorkflowView }) | { readonly kind: 'idle' };

/** Where the cancellation of the run stands: offered, awaiting confirmation, sent, or no longer offered. */
type CancelStep = 'offer' | 'confirm' | 'sending' | 'gone';

const localWrites = (): boolean => document.documentElement.dataset['localWrites'] === 'true';

const NO_WORKFLOW: RunWorkflowView = { kind: 'failed', reason: 'rejected' };

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}${FLAME_STYLE}${SEQUENCE_STYLE}
:host { display: block; }
.back { display: inline-block; margin: 0 0 var(--pos-s4); color: var(--pos-accent); font-weight: 500; text-decoration: none; border-radius: 2px; }
.back:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
@media (hover: hover) and (pointer: fine) { .back:hover { text-decoration: underline; } }
.facts { margin: 0 0 var(--pos-s1); }
.lead { margin: 0 0 var(--pos-s4); color: var(--pos-muted); max-width: 80ch; }
details.alt { margin-top: var(--pos-s2); }
details.alt summary { cursor: pointer; color: var(--pos-accent); font-weight: 500; border-radius: 2px; width: fit-content; }
details.alt summary:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.flame-table { margin-top: var(--pos-s2); }
.flame-table td, .flame-table th { padding: var(--pos-s1) var(--pos-s3); }
.flame-table tbody tr { cursor: default; }
.pos-card-header h2 { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); font-size: var(--pos-fs-xl); }
.cancel { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); margin: var(--pos-s2) 0 0; }
pos-tabs { margin-top: var(--pos-s6); }
`);

const TABS = [
  { id: 'flamegraph', label: 'Flamegraph', icon: FLAMEGRAPH_ICON },
  { id: 'sequence', label: 'Diagramme de séquence', icon: SEQUENCE_ICON },
  { id: 'journal', label: 'Journal', icon: JOURNAL_ICON },
  { id: 'conversation', label: 'Conversation', icon: CONVERSATION_ICON },
] as const;

/**
 * <nexus-run-page run-id="…"> : un run en pleine page, l'en-tête en carte puis quatre onglets, le flamegraph,
 * le diagramme de séquence, le journal et la conversation. Les diagrammes se redessinent à `shell-resized`, une fois par repli de la barre.
 */
export class RunPageElement extends ReactiveElement<State> {
  static observedAttributes = ['run-id'];
  static override sheets = [POSITRONIC_SHEET, JOURNAL_SHEET, SHEET];
  private last: State | null = null;

  private readonly stateSlot = h('div', {});
  private readonly runTitle = h('h2', {});
  private readonly facts = h('p', { class: 'facts' });
  private readonly meta = h('p', { class: 'meta' });
  private readonly link = h('p', { class: 'workflow-link' });
  private readonly cost = h('div', {});
  private readonly cancelSlot = h('div', {});
  private cancelStep: CancelStep = 'offer';
  private cancelNote: string | null = null;
  private cancellable: string | null = null; // the id of the run when it can be cancelled
  private readonly card = h('article', { class: 'pos-card' }, h('header', { class: 'pos-card-header' }, this.runTitle), this.facts, this.meta, this.link, this.cancelSlot, this.cost);
  private readonly flame = h('div', {});
  private readonly sequence = h('div', {});
  private readonly journal = h('ol', { class: 'journal', 'aria-label': 'Journal du run' });
  private readonly conversation = h('nexus-run-conversation' as 'div', {});
  private readonly tabs = Object.assign(h('pos-tabs' as 'div', { selected: 'flamegraph' },
    h('div', { slot: 'flamegraph' },
      h('p', { class: 'lead' }, "Le temps du run de gauche à droite. Le run occupe la première rangée ; chaque étape est une barre de la largeur de sa durée, et les étapes d'un sous-workflow sont une rangée plus bas."),
      this.flame),
    h('div', { slot: 'sequence' },
      h('p', { class: 'lead' }, "Les acteurs du workflow et ses étapes, dans l'ordre : awf appelle l'acteur de chaque étape (agent, commande, script, service, plugin, sous-workflow) et en reçoit le résultat. Un tiret remplace une heure qu'aucune source ne donne ; les échanges avec l'opérateur et le tableau de bord sont dans le journal."),
      this.sequence),
    h('div', { slot: 'journal' }, this.journal),
    h('div', { slot: 'conversation' }, this.conversation),
  ), { tabs: TABS });
  private readonly page = h('div', {}, this.card, this.tabs);

  private readonly resized = (): void => {
    if (this.last?.kind === 'ready') this.draw(this.last);
  };

  connectedCallback(): void {
    super.connectedCallback();
    document.addEventListener('shell-resized', this.resized);
  }

  disconnectedCallback(): void {
    document.removeEventListener('shell-resized', this.resized);
    super.disconnectedCallback();
  }

  attributeChangedCallback(): void {
    this.restart();
  }

  protected override mount(): void {
    this.root.append(h('a', { class: 'back', href: './' }, '← Liste des runs'), this.stateSlot);
  }

  protected state$(): Observable<State> {
    const id = this.getAttribute('run-id');
    if (id === null || id === '') {
      return of<State>({ kind: 'idle' });
    }
    const { followRun, runWorkflows } = services();
    return combineLatest([followRun.execute(id), runWorkflows === undefined ? of(NO_WORKFLOW) : runWorkflows.execute(id)]).pipe(
      map(([view, workflow]): State => ({ ...view, workflow })),
    );
  }

  protected render(state: State): void {
    this.last = state;
    if (state.kind !== 'ready') {
      this.stateSlot.replaceChildren(this.placeholder(state));
      return;
    }
    const { run, requests } = state.value;
    const now = services().clock.now();
    const status = runStatus(withRequests([run], requests)[0] ?? run);
    this.runTitle.replaceChildren(`${run.workflow} : `, h('span', { class: `pill ${status.css}` }, `${status.glyph} ${status.label}`));
    this.facts.textContent = [...(run.project === null ? [] : [`Projet ${run.project}`]), `durée ${formatDuration(durationMs(run, now))}`, ...(run.finishedAt === null ? ['en cours'] : [])].join(' · ');
    this.meta.textContent = [run.id, `démarré à ${formatTime(run.startedAt)}`, ...(run.requestedAt === undefined ? [] : [`demandé à ${formatTime(run.requestedAt)}`])].join(' · ');
    this.link.replaceChildren(run.workflowReadable
      ? h('a', { class: 'link', href: `editor?run=${encodeURIComponent(run.id)}` }, 'Voir le workflow dans l\'éditeur')
      : "Le workflow de ce run n'est pas consultable dans l'éditeur : le tableau de bord n'a pas son fichier.");
    // ponytail: un nouvel élément seulement quand le run change, pour ne pas relire le coût à chaque événement du run
    if (this.cost.firstElementChild?.getAttribute('run') !== run.id) this.cost.replaceChildren(h('nexus-cost-detail' as 'div', { run: run.id }));
    const cancellable = localWrites() && (run.status === 'pending' || run.status === 'running') ? run.id : null;
    if (cancellable !== this.cancellable) {
      if (cancellable !== null) { // another run: its cancellation starts over
        this.cancelStep = 'offer';
        this.cancelNote = null;
      }
      this.cancellable = cancellable;
      this.drawCancel();
    }
    fillJournal(this.journal, run, journalOf(run, requests, now));
    if (this.conversation.getAttribute('run-id') !== run.id) this.conversation.setAttribute('run-id', run.id);
    if (this.stateSlot.firstChild !== this.page) this.stateSlot.replaceChildren(this.page);
    this.draw(state);
  }

  /** « Annuler le run », its confirmation and the message of the last attempt; drawn again only when one of them changes. */
  private drawCancel(): void {
    const note = this.cancelNote === null ? [] : [h('p', { class: 'note', role: 'status' }, this.cancelNote)];
    if (this.cancellable === null || this.cancelStep === 'gone') {
      this.cancelSlot.replaceChildren(...note);
      return;
    }
    const button = (label: string, css: string, step: CancelStep | (() => void)) => {
      const el = h('button', { type: 'button', class: css }, label);
      if (this.cancelStep === 'sending') el.disabled = true;
      el.addEventListener('click', typeof step === 'function' ? step : () => this.moveCancel(step, null));
      return el;
    };
    const buttons = this.cancelStep === 'offer'
      ? [button('Annuler le run', 'pos-chip', 'confirm')]
      : [button("Confirmer l'annulation", 'pos-button', () => void this.sendCancel()), button('Garder le run', 'pos-chip', 'offer')];
    this.cancelSlot.replaceChildren(h('div', { class: 'cancel' }, ...buttons), ...note);
  }

  private moveCancel(step: CancelStep, note: string | null): void {
    this.cancelStep = step;
    this.cancelNote = note;
    this.drawCancel();
  }

  private async sendCancel(): Promise<void> {
    const runId = this.cancellable;
    if (runId === null) return;
    this.moveCancel('sending', null);
    const outcome = await cancelRun(runControl(), runId);
    const over = outcome.kind === 'requested' || outcome.reason === 'run-finished';
    this.moveCancel(over ? 'gone' : 'offer', cancelMessage(outcome));
  }

  /** Draws both diagrams again; D3 replaces their nodes, so the open tables and the focus of a node are carried over. */
  private draw(state: Extract<State, { kind: 'ready' }>): void {
    const { run, requests } = state.value;
    const now = services().clock.now();
    const width = Math.max(320, this.clientWidth || 960); // jsdom n'a pas de mise en page : une largeur fixe garde le rendu testable
    const panels = [this.flame, this.sequence];
    const active = this.root.activeElement;
    const focused = active !== null && panels.some((p) => p.contains(active)) ? active.getAttribute('data-key') : null;
    const open = panels.map((p) => [...p.querySelectorAll('details')].map((d) => d.open));
    this.flame.replaceChildren(flameGraph(run, now, width));
    this.sequence.replaceChildren(state.workflow.kind === 'loading'
      ? h('p', { class: 'note', role: 'status' }, 'Lecture de la définition du workflow…')
      : sequenceDiagram(run, requests, state.workflow.kind === 'ready' ? state.workflow.value.workflow : null, width));
    panels.forEach((p, i) => p.querySelectorAll('details').forEach((d, j) => { d.open ||= open[i]?.[j] === true; }));
    if (focused !== null) {
      [...this.root.querySelectorAll<SVGGElement>('[data-key]')].find((n) => n.getAttribute('data-key') === focused)?.focus();
    }
  }

  private placeholder(state: Exclude<State, { kind: 'ready' }>): HTMLElement {
    switch (state.kind) {
      case 'idle':
        return h('div', { class: 'empty', role: 'status' }, h('p', { class: 'empty-title' }, 'Aucun run indiqué'), h('p', {}, "L'adresse de la page ne nomme pas de run. Revenez à la liste pour en choisir un."));
      case 'loading':
        return h('div', { role: 'status', 'aria-busy': 'true' }, h('p', { class: 'sr-only' }, 'Chargement du run…'), h('span', { class: 'skeleton-bar w-title', 'aria-hidden': 'true' }), h('span', { class: 'skeleton-bar w-chart', 'aria-hidden': 'true' }));
      case 'failed':
        return problem('Le run', state.reason, () => this.restart());
    }
  }
}
