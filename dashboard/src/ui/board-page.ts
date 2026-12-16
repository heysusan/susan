import { BehaviorSubject, combineLatest, map, type Observable, type Subscription } from 'rxjs';
import { CARDS_PER_STEP, type BoardCard, type BoardView, type LaunchOutcome } from '../application/board';
import type { View } from '../application/usecases';
import type { BacklogItem, Priority } from '../domain/backlog';
import {
  CLIENT_LANES,
  clientSelection,
  clientSelectionParams,
  DEFAULT_SELECTION,
  filterOfSelection,
  laneKeyOf,
  LANES,
  matchesSelection,
  parseSelection,
  selectionParams,
  togglePriority,
  type KanbanItem,
  type Lanes,
  type Milestone,
  type MilestoneChoice,
  type RunCause,
  type RunProgress,
  type SavedView,
  type Selection,
} from '../domain/kanban';
import { needsProjectPreparation, projectLabel, UNLOADED_REPOSITORIES, type RepositoryDirectory } from '../domain/repositories';
import { PREPARABLE_REFUSALS } from '../domain/readiness';
import { archiveStageOf, cardOffers, COLUMNS, designStageOf, pullRequestToOpen, WORKFLOW_OF, type ActionOffer, type BoardAction, type Column, type RunAction } from '../domain/board';
import { pullRequestUrl } from '../domain/forge-links';
import { backlogFailure, NO_LOCAL_WRITES } from './backlog-messages';
import { lastRunView, status } from './backlog-page';
import { boardReadFailure, boardSummary, moreCards, VIEW_NAME_REQUIRED, viewKeptOnPage, disabledReason, EMPTY_COLUMN, failureLine, formatEstimate, launchNotStarted, mergeCause, NO_ESTIMATE, NOT_AN_ACCEPTOR, NOTHING_TO_MERGE, advancePending, toolingChanged, planFailure, PREPARING_PROJECT, progressReason, reviewLine, RUN_ACTIVE, runningSince, runStepLine, stageLine, stepsDoneText, tasksLine } from './board-messages';
import { SHEET } from './board-page-style';
import { boardFeed, changeBoard, followConversation, pageVisibility, savedViews } from './board-services';
import { budgetHref } from './budget-gauge';
import { DiscussionPanel } from './discussion-panel';
import { h, keyed, type Child } from './dom';
import { ItemEdits } from './item-edits';
import { milestoneTitle, PlanEdits } from './plan-edits';
import { ACTION, ACTION_ICON, actionLabel, ANSWER, BLOCKED, COLUMN, REQUEST_STATUS, reviewStatusLabel, runHref, STAGE, STATUS, STOPPED_FOR_BUDGET } from './labels';
import { iconLabel } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { fillRepositoryList, repositoryList } from './project-field';
import { ReactiveElement } from './reactive-element';
import { repositoryCatalog } from './repositories-services';
import { services } from './services';
import { GATE_HISTORY_UNREAD, gateHistoryLines } from './gate-history';

/** The state of the cards that the page holds itself. */
interface CardState {
  readonly busy: ReadonlySet<string>;
  readonly launching: ReadonlyMap<string, BoardAction>;
  readonly messages: ReadonlyMap<string, string>;
}

interface Page {
  readonly board: View<BoardView>;
  /** The cards whose action waits for its answer, the failure message of each card, the item of the open discussion panel. */
  readonly busy: ReadonlySet<string>;
  /** The action whose start request waits for its answer, per card. */
  readonly launching: ReadonlyMap<string, BoardAction>;
  readonly messages: ReadonlyMap<string, string>;
  readonly discussion: string | null;
  /** The repositories of the forge, unloaded until read: the choices of « Attribuer un projet » and the names shown on the cards. */
  readonly repositories: RepositoryDirectory;
  /** The filters, the lanes and the search, as the URL holds them. */
  readonly selection: Selection;
  readonly views: readonly SavedView[];
  readonly viewForm: ViewForm;
}

/** The inline form « Enregistrer comme vue »: closed, open, or open with its error; `notice` follows a save. */
interface ViewForm {
  readonly open: boolean;
  readonly error: boolean;
  readonly notice: string | null;
}

/** A column of the board as the page builds it once: its section, the number of its cards, its list and its « more ». */
interface ColumnNodes {
  readonly section: HTMLElement;
  readonly count: HTMLElement;
  readonly empty: HTMLElement;
  readonly list: HTMLElement;
  readonly more: HTMLButtonElement;
}

/** A lane of the board: its section, the number of its cards, and its seven columns. */
interface LaneNodes {
  readonly section: HTMLElement;
  readonly label: HTMLElement;
  readonly count: HTMLElement;
  readonly columns: ReadonlyMap<Column, ColumnNodes>;
}

/** What the server wrote on `<html>`: whether the page may launch runs, and which project its repository validates. */
const localWrites = (): boolean => document.documentElement.dataset['localWrites'] === 'true';

// ponytail: the page shows NO_LOCAL_WRITES once and hides the offers disabled with local-writes; show them disabled when the page tests ask for it.
const writable = (o: ActionOffer): boolean => o.reason !== 'local-writes';
/** The public address of the forge that the server writes on <html>; empty without forge. */
const forgeUrl = (): string => document.documentElement.dataset['forgeUrl'] ?? '';

const PRIORITIES: readonly Priority[] = ['P0', 'P1', 'P2', 'P3'];
const LANE_LABEL: Record<Lanes, string> = { none: 'Aucun', client: 'Par client', repository: 'Par dépôt', milestone: 'Par milestone', priority: 'Par priorité' };
const NO_LANE_LABEL: Record<Exclude<Lanes, 'none'>, string> = {
  client: 'Sans client', repository: 'Sans dépôt', milestone: 'Sans milestone', priority: 'Sans priorité',
};
const SUGGESTIONS = 3;

/** The item named by `?discussion=` of the address, or null. */
const discussionOfAddress = (): string | null => new URLSearchParams(window.location.search).get('discussion');

/** The address of the page with `?discussion=<id>`, or without it for null; the other parameters stay. */
function discussionAddress(id: string | null): string {
  const query = new URLSearchParams(window.location.search);
  if (id === null) query.delete('discussion');
  else query.set('discussion', id);
  const q = query.toString();
  return `${window.location.pathname}${q === '' ? '' : `?${q}`}`;
}

/** How often the « depuis N min » of the active runs is written again, without reading the board. */
const SINCE_REFRESH_MS = 60_000;

/** A bar of progress, its value written for a screen reader: the text next to it says the same, never the colour alone. */
function progressBar(label: string, value: number, max: number, valueText: string): HTMLElement {
  const fill = h('span', {});
  fill.style.width = `${Math.round((Math.min(value, max) / max) * 100)}%`;
  return h('div', {
    class: 'progress-bar', role: 'progressbar', 'aria-label': label,
    'aria-valuemin': '0', 'aria-valuenow': String(value), 'aria-valuemax': String(max), 'aria-valuetext': valueText,
  }, fill);
}

/** What finds a focusable element of a card again once the card is rebuilt: its tag, its link and its text. */
const focusKey = (el: Element): string => `${el.tagName}|${el.getAttribute('href') ?? ''}|${el.textContent ?? ''}`;


/**
 * <nexus-board-page>: the kanban of the changes. Filters by client, milestone and priority, held in the URL and sent to
 * GET /api/board; seven columns, optionally cut in lanes; one card per Task item, with the actions of each card.
 *
 * `client="<owner>"`, read when the element is connected, makes it the kanban of the page of that client: its client is
 * fixed, without client filter nor saved views, its cards are grouped by repository by default, and the URL keeps
 * `owner=<owner>` before the selection.
 */
export class BoardPageElement extends ReactiveElement<Page> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private readonly busy$ = new BehaviorSubject<ReadonlySet<string>>(new Set());
  private readonly launching$ = new BehaviorSubject<ReadonlyMap<string, BoardAction>>(new Map());
  /** The cards whose last launch was refused for a prerequisite that « Préparer le dépôt » fixes. */
  private readonly notReady = new Set<string>();
  /** The tooling paths of the last 409 `tooling_changed` of each card, listed under its message. */
  private readonly toolingPaths = new Map<string, readonly string[]>();
  /** The list of « Historique de la porte » of each gated card, kept across renders. */
  private readonly histories = new Map<string, HTMLElement>();
  /** The « Préparer le dépôt » of each card and lane, kept across renders so that an open panel stays open. */
  private readonly preparations = new Map<string, HTMLElement>();
  private readonly messages$ = new BehaviorSubject<ReadonlyMap<string, string>>(new Map());
  private readonly discussion$ = new BehaviorSubject<string | null>(null);
  /** The open panel, kept across renders so that its text stays. */
  private panel: { readonly id: string; readonly view: DiscussionPanel; readonly following: Subscription | null } | null = null;
  /** Whether the open panel pushed its address, so that closing it goes back. */
  private pushed = false;
  /** The item whose opening button takes the focus after the next render. */
  private refocus: string | null = null;
  private readonly onPopState = (): void => {
    const id = discussionOfAddress();
    if (id !== this.discussion$.value) {
      this.refocus = id === null ? this.discussion$.value : null;
      this.pushed = id !== null;
      this.discussion$.next(id);
    }
  };
  private readonly repositories$ = new BehaviorSubject<RepositoryDirectory>(UNLOADED_REPOSITORIES);
  private readonly selection$ = new BehaviorSubject<Selection>(DEFAULT_SELECTION);
  private readonly views$ = new BehaviorSubject<readonly SavedView[]>([]);
  private readonly viewForm$ = new BehaviorSubject<ViewForm>({ open: false, error: false, notice: null });
  private readonly repositoryList = repositoryList();
  /** Every milestone met on a card since the page opened: the choices of « Milestone » stay when one is selected. */
  private readonly milestones = new Map<number, Milestone>();
  private following: Subscription | null = null;
  private sinceTicker: ReturnType<typeof setInterval> | null = null;
  /** The client of the page of a client; null on the board of every client. */
  private client: string | null = null;
  private readonly edits = new ItemEdits({ assign: (item, project) => void this.assign(item, project), close: (item, reason) => void this.close(item, reason) });
  private readonly plans = new PlanEdits({
    setPriority: (item, priority) => void this.setPriority(item, priority),
    setMilestone: (item, milestone) => void this.setMilestone(item, milestone),
    milestones: (repository) => this.board.milestones(repository),
  });

  private readonly localNotice = h('div');
  private readonly summary = h('p', { class: 'summary', role: 'status' });
  private readonly gauges = h('div', { class: 'gauges' });
  private readonly search = h('input', { type: 'search', id: 'board-search', placeholder: 'Rechercher…', autocomplete: 'off' });
  private readonly milestoneSelect = h('select', { id: 'board-milestone' });
  private readonly lanesSelect = h('select', { id: 'board-lanes' });
  private readonly selectedClients = h('ul', { class: 'selected', 'aria-label': 'Clients sélectionnés' });
  private readonly clientInput = h('input', { type: 'text', id: 'board-client', list: 'board-clients', placeholder: 'Ajouter un client…', autocomplete: 'off' });
  private readonly clientOptions = h('datalist', { id: 'board-clients' });
  private readonly suggestions = h('div', { class: 'suggestions' });
  private readonly clearClients = h('button', { type: 'button', class: 'pos-chip' }, 'Tout effacer');
  private readonly saveView = h('button', { type: 'button', class: 'pos-chip' }, 'Enregistrer comme vue');
  private readonly viewName = h('input', { type: 'text', id: 'board-view-name', autocomplete: 'off' });
  private readonly viewError = h('p', { class: 'error', id: 'board-view-name-error', hidden: '' });
  private readonly viewForm = h('form', { class: 'view-form', novalidate: '', hidden: '' });
  private readonly viewList = h('div', { class: 'views', role: 'group', 'aria-label': 'Vues enregistrées' });
  private readonly viewNotice = h('p', { class: 'notice', role: 'status', hidden: '' });
  private readonly priorityChips = new Map<Priority | null, HTMLButtonElement>(
    [null, ...PRIORITIES].map((p) => [p, h('button', { type: 'button', class: 'pos-chip', 'aria-pressed': 'false' }, p ?? 'Toutes priorités')]),
  );
  private readonly stateSlot = h('div', { class: 'state' });
  private readonly boardEl = h('div', { class: 'board', role: 'region', 'aria-label': 'Colonnes du kanban', tabindex: '0' });
  private readonly lanesEl = h('div', { class: 'lanes' });
  private readonly columns = new Map(COLUMNS.map((c) => [c, this.columnNodes(c, 'h3')] as const));
  private readonly lanes = new Map<string, LaneNodes>();
  /** What each list of the filters was last built from: a list is rebuilt only when it changes, so that its focus stays. */
  private readonly built = new Map<string, string>();

  private get board() {
    return changeBoard();
  }

  protected state$(): Observable<Page> {
    return combineLatest([
      this.board.state$(), this.busy$, this.launching$, this.messages$, this.discussion$, this.repositories$, this.selection$, this.views$, this.viewForm$,
    ]).pipe(
      map(([board, busy, launching, messages, discussion, repositories, selection, views, viewForm]) => ({
        board, busy, launching, messages, discussion, repositories, selection, views, viewForm,
      })),
    );
  }

  override connectedCallback(): void {
    this.client = this.getAttribute('client') || null;
    const query = new URLSearchParams(window.location.search);
    const selection = this.client === null ? parseSelection(query) : clientSelection(query, this.client);
    this.selection$.next(selection);
    this.views$.next(savedViews().load());
    this.pushed = false;
    this.discussion$.next(discussionOfAddress());
    super.connectedCallback();
    window.addEventListener('popstate', this.onPopState);
    this.following?.unsubscribe();
    this.following = this.board.follow(boardFeed(), pageVisibility());
    if (this.sinceTicker !== null) clearInterval(this.sinceTicker);
    this.sinceTicker = setInterval(() => this.writeSince(), SINCE_REFRESH_MS);
    void this.board.select(filterOfSelection(selection));
    void repositoryCatalog().load().then((d) => this.repositories$.next(d));
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('popstate', this.onPopState);
    this.following?.unsubscribe();
    this.following = null;
    if (this.sinceTicker !== null) clearInterval(this.sinceTicker);
    this.sinceTicker = null;
  }

  /** Writes again how long each active run has been running, in place. */
  private writeSince(): void {
    const now = services().clock.now();
    for (const time of this.root.querySelectorAll<HTMLTimeElement>('time[data-since]')) {
      time.textContent = runningSince(new Date(time.dateTime), now);
    }
  }

  protected override mount(): void {
    this.addEventListener('nexus-repository-prepared', () => void this.board.refresh());
    this.lanesSelect.append(...(this.client === null ? LANES : CLIENT_LANES).map((l) => h('option', { value: l }, LANE_LABEL[l])));
    this.boardEl.append(...[...this.columns.values()].map((c) => c.section));
    this.search.addEventListener('input', () => this.change({ ...this.selection$.value, search: this.search.value }));
    this.milestoneSelect.addEventListener('change', () => {
      const value = this.milestoneSelect.value;
      const choice: MilestoneChoice = /^[0-9]+$/.test(value) ? Number(value) : (value as MilestoneChoice);
      this.change({ ...this.selection$.value, milestone: choice });
    });
    this.lanesSelect.addEventListener('change', () => this.change({ ...this.selection$.value, lanes: this.lanesSelect.value as Lanes }));
    const clientForm = h(
      'form',
      { class: 'add-client' },
      h('label', { for: this.clientInput.id, class: 'visually-hidden' }, 'Ajouter un client'),
      this.clientInput,
      this.clientOptions,
    );
    clientForm.addEventListener('submit', (e) => {
      e.preventDefault();
      this.addClient(this.clientInput.value);
    });
    // a choice in the datalist adds the client at once, without Enter
    this.clientInput.addEventListener('input', (e) => {
      if ((e as InputEvent).inputType === 'insertReplacementText') this.addClient(this.clientInput.value);
    });
    this.clearClients.addEventListener('click', () => {
      this.change({ ...this.selection$.value, clients: [] });
      this.clientInput.focus();
    });
    this.saveView.addEventListener('click', () => {
      this.viewForm$.next({ open: true, error: false, notice: null });
      requestAnimationFrame(() => this.viewName.focus());
    });
    this.buildViewForm();
    for (const [priority, chip] of this.priorityChips) {
      chip.addEventListener('click', () => this.change(togglePriority(this.selection$.value, priority)));
    }

    const header = h(
      'header',
      { class: 'pos-card-header' },
      h('h2', {}, 'Kanban'),
      h(
        'div',
        { class: 'pos-card-tools' },
        h('div', { class: 'field' }, h('label', { for: this.milestoneSelect.id }, 'Milestone'), this.milestoneSelect),
        h('div', { class: 'field' }, h('label', { for: this.lanesSelect.id }, 'Couloirs'), this.lanesSelect),
      ),
    );
    const clientFilter = h(
        'div',
        { class: 'clients', role: 'group', 'aria-labelledby': 'board-clients-label' },
        h('span', { class: 'filter-label', id: 'board-clients-label' }, 'Clients'),
        this.selectedClients,
        clientForm,
        this.suggestions,
        this.clearClients,
        this.saveView,
        this.viewList,
      );
    // the page of a client has its client fixed: a saved view, which names clients, would leave it
    clientFilter.hidden = this.client !== null;
    const newIdea = h('a', { href: 'backlog', class: 'pos-button primary' }, 'Nouvelle idée');
    newIdea.hidden = this.client !== null;
    const filters = h(
      'div',
      { class: 'filters' },
      clientFilter,
      this.viewForm,
      this.viewNotice,
      h('div', { class: 'priorities', role: 'group', 'aria-label': 'Priorité' }, ...this.priorityChips.values()),
    );
    const top = h(
      'div',
      { class: 'top' },
      this.summary,
      h('div', { class: 'top-tools', role: 'search' }, h('label', { for: this.search.id, class: 'visually-hidden' }, 'Rechercher une carte'), this.search,
        newIdea),
    );
    this.root.append(this.localNotice, top, h('section', { class: 'pos-card kanban', 'aria-labelledby': 'board-kanban' }, header, filters, this.stateSlot), this.repositoryList);
    header.querySelector('h2')!.id = 'board-kanban';
  }

  /** The inline form that names the current selection; no `window.prompt`. */
  private buildViewForm(): void {
    const cancel = h('button', { type: 'button', class: 'pos-chip' }, 'Annuler');
    this.viewForm.append(
      h('div', {}, h('label', { for: this.viewName.id }, 'Nom de la vue'), this.viewName, this.viewError),
      h('div', { class: 'offer' }, h('button', { type: 'submit', class: 'pos-button primary' }, 'Enregistrer'), cancel),
    );
    cancel.addEventListener('click', () => {
      this.viewName.value = '';
      this.viewForm$.next({ open: false, error: false, notice: null });
      this.saveView.focus();
    });
    this.viewForm.addEventListener('submit', (e) => {
      e.preventDefault();
      const name = this.viewName.value.trim();
      if (name === '') {
        this.viewForm$.next({ open: true, error: true, notice: null });
        this.viewName.focus();
        return;
      }
      const query = selectionParams(this.selection$.value).toString();
      const views = [...this.views$.value.filter((v) => v.name !== name), { name, query }];
      const kept = savedViews().save(views);
      this.views$.next(views);
      this.viewName.value = '';
      this.viewForm$.next({ open: false, error: false, notice: kept ? null : viewKeptOnPage(name) });
    });
  }

  private addClient(value: string): void {
    const client = value.trim();
    this.clientInput.value = '';
    const s = this.selection$.value;
    if (client === '' || s.clients.some((c) => c.toLowerCase() === client.toLowerCase())) {
      return;
    }
    this.change({ ...s, clients: [...s.clients, client] });
  }

  /** Applies a new selection: the URL follows, and the board is read again when the filter of the server changes. */
  private change(next: Selection): void {
    const before = filterOfSelection(this.selection$.value);
    this.selection$.next(next);
    const q = (this.client === null ? selectionParams(next) : clientSelectionParams(next, this.client)).toString();
    window.history.replaceState(window.history.state, '', `${window.location.pathname}${q === '' ? '' : `?${q}`}`);
    const after = filterOfSelection(next);
    if (JSON.stringify(before) !== JSON.stringify(after)) {
      void this.board.select(after);
    }
  }

  protected render({ board, busy, launching, messages, discussion, repositories, selection, views, viewForm }: Page): void {
    fillRepositoryList(this.repositoryList, repositories);
    this.edits.repositories = repositories;
    if (localWrites() === (this.localNotice.firstChild !== null)) {
      this.localNotice.replaceChildren(...(localWrites() ? [] : [h('p', { class: 'notice', role: 'status' }, NO_LOCAL_WRITES)]));
    }
    this.renderFilters(board.kind === 'ready' ? board.value : null, selection, views, viewForm);
    if (board.kind === 'loading') {
      this.stateSlot.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement des changes…'));
      return;
    }
    if (board.kind === 'failed') {
      this.stateSlot.replaceChildren(h('p', { class: 'problem', role: 'alert' }, boardReadFailure(board.reason === 'unreachable' ? 'unreachable' : 'rejected')));
      return;
    }
    const now = services().clock.now();
    const shown = new Map(COLUMNS.map((c) => [c, (board.value.columns.get(c) ?? []).filter((card) => matchesSelection(card.item, selection, now))]));
    // the search and two milestone choices apply to the cards read: the counts are then those of the cards shown
    const local = selection.search.trim() !== '' || selection.milestone === 'late' || selection.milestone === 'due-this-week';
    const countOf = (c: Column): number => (local ? shown.get(c)!.length : (board.value.totals.get(c) ?? 0));
    const cards = COLUMNS.reduce((sum, c) => sum + countOf(c), 0);
    const clients = selection.clients.length > 0 ? selection.clients.length : board.value.clients.length;
    this.summary.textContent = boardSummary(cards, clients);

    const page = { busy, launching, messages };
    const projects = [...new Set([...board.value.columns.values()].flatMap((cards) => cards.flatMap((c) => (c.item.project === null ? [] : [c.item.project]))))];
    keyed(
      this.gauges,
      projects,
      (p) => p,
      (p) => h('nexus-budget-gauge' as 'div', { project: p }),
      () => undefined,
    );
    if (selection.lanes === 'none') {
      for (const [c, nodes] of this.columns) {
        this.fillColumn(nodes, c, shown.get(c)!, countOf(c), page, 'h4');
        const hidden = (board.value.totals.get(c) ?? 0) - (board.value.columns.get(c)?.length ?? 0);
        nodes.more.hidden = hidden <= 0 || !this.board.canShowMore(c);
        nodes.more.textContent = moreCards(Math.min(hidden, CARDS_PER_STEP));
      }
      if (this.stateSlot.firstChild !== this.gauges || this.stateSlot.lastChild !== this.boardEl) {
        this.stateSlot.replaceChildren(this.gauges, this.boardEl);
      }
    } else {
      this.renderLanes(selection.lanes, shown, page);
      if (this.stateSlot.firstChild !== this.gauges || this.stateSlot.lastChild !== this.lanesEl) {
        this.stateSlot.replaceChildren(this.gauges, this.lanesEl);
      }
    }
    this.renderPanel(board.value, discussion);
    if (this.refocus !== null) {
      const id = this.refocus;
      this.refocus = null;
      [...this.root.querySelectorAll<HTMLElement>('[data-opens-discussion]')].find((b) => b.dataset['opensDiscussion'] === id)?.focus();
    }
  }

  /**
   * Opens, keeps or removes the panel of `id`. The mode is read when the panel opens: answer for a card that offers « Répondre »,
   * revision for one that offers « Traiter les remarques »; an item with no card or no mode closes it and removes the parameter.
   */
  private renderPanel(board: BoardView, id: string | null): void {
    const card = id === null ? undefined : [...board.columns.values()].flat().find((c) => c.item.id === id);
    if (this.panel !== null && (card === undefined || this.panel.id !== id)) {
      this.panel.view.dispose();
      this.panel.following?.unsubscribe();
      this.panel.view.element.remove();
      this.panel = null;
    }
    if (card === undefined || this.panel !== null) {
      if (id !== null && card === undefined) this.leavePanel();
      return;
    }
    const offers = cardOffers(card.item, card.lastRun, { localWrites: localWrites(), repositories: this.edits.repositories }).filter(writable).map((o) => o.action);
    const { item, lastRun } = card;
    const handlers = {
      close: () => this.closeDiscussion(),
      revise: (request: string) => {
        this.closeDiscussion();
        void this.revise(item, request);
      },
    };
    if (offers.includes('revise')) {
      this.panel = { id: item.id, view: new DiscussionPanel(item, handlers), following: null };
    } else if (offers.includes('answer') && lastRun.kind !== 'none') {
      const { follow, following } = followConversation(lastRun.id);
      this.panel = { id: item.id, view: new DiscussionPanel(item, handlers, follow), following };
    } else {
      this.leavePanel();
      return;
    }
    this.root.append(this.panel.view.element);
    this.panel.view.focus();
  }

  /** No panel for the address: the parameter leaves it. */
  private leavePanel(): void {
    window.history.replaceState(window.history.state, '', discussionAddress(null));
    this.pushed = false;
    this.discussion$.next(null);
  }

  private openDiscussion(id: string): void {
    window.history.pushState(window.history.state, '', discussionAddress(id));
    this.pushed = true;
    this.discussion$.next(id);
  }

  /** Closes the panel: back after its own push, the parameter removed from the address after a load with it. */
  private closeDiscussion(): void {
    if (this.pushed) {
      window.history.back();
    } else {
      window.history.replaceState(window.history.state, '', discussionAddress(null));
    }
    this.pushed = false;
    this.refocus = this.discussion$.value;
    this.discussion$.next(null);
  }

  private renderFilters(view: BoardView | null, selection: Selection, views: readonly SavedView[], form: ViewForm): void {
    if (this.root.activeElement !== this.search && this.search.value !== selection.search) {
      this.search.value = selection.search;
    }
    this.lanesSelect.value = selection.lanes;
    if (view !== null) {
      for (const card of [...view.columns.values()].flat()) {
        const m = card.item.milestone;
        if (m !== null) this.milestones.set(m.id, m);
      }
    }
    const known = [...this.milestones.values()].sort(
      (a, b) => (a.dueOn?.getTime() ?? Infinity) - (b.dueOn?.getTime() ?? Infinity) || a.title.localeCompare(b.title, 'fr'),
    );
    const options: [string, string][] = [
      ['all', 'Toutes'], ['due-this-week', 'Échéance cette semaine'], ['late', 'En retard'], ['none', 'Sans milestone'],
      ...known.map((m): [string, string] => [String(m.id), milestoneTitle(m)]),
    ];
    if (options.map(([v, t]) => `${v}=${t}`).join('\n') !== [...this.milestoneSelect.options].map((o) => `${o.value}=${o.text}`).join('\n')) {
      this.milestoneSelect.replaceChildren(...options.map(([value, label]) => h('option', { value }, label)));
    }
    this.milestoneSelect.value = String(selection.milestone);

    const counts = view?.clients ?? [];
    this.rebuild('options', counts.map((c) => c.client).join('\n'), this.clientOptions, () => counts.map((c) => h('option', { value: c.client })));
    this.rebuild('selected', selection.clients.join('\n'), this.selectedClients, () =>
      selection.clients.map((client) => {
        const remove = h('button', { type: 'button', class: 'remove', 'aria-label': `Retirer ${client} du filtre` }, h('span', { 'aria-hidden': 'true' }, '×'));
        remove.addEventListener('click', () => {
          const s = this.selection$.value;
          this.change({ ...s, clients: s.clients.filter((c) => c !== client) });
          this.clientInput.focus();
        });
        return h('li', { class: 'client-chip' }, h('span', {}, client), remove);
      }),
    );
    const selected = new Set(selection.clients.map((c) => c.toLowerCase()));
    const suggested = [...counts]
      .filter((c) => !selected.has(c.client.toLowerCase()))
      .sort((a, b) => b.cards - a.cards || a.client.localeCompare(b.client, 'fr'))
      .slice(0, SUGGESTIONS);
    this.rebuild('suggestions', suggested.map((c) => c.client).join('\n'), this.suggestions, () =>
      suggested.map((c) => {
        const chip = h('button', { type: 'button', class: 'pos-chip suggestion' }, `+ ${c.client}`);
        chip.addEventListener('click', () => {
          this.addClient(c.client);
          this.clientInput.focus();
        });
        return chip;
      }),
    );
    this.clearClients.hidden = selection.clients.length === 0;

    const current = selectionParams(selection).toString();
    this.rebuild('views', JSON.stringify([views, current]), this.viewList, () =>
      views.map((v) => {
        const chip = h('button', { type: 'button', class: 'pos-chip', 'aria-pressed': String(v.query === current) }, v.name);
        chip.addEventListener('click', () => this.change(parseSelection(new URLSearchParams(v.query))));
        return chip;
      }),
    );
    this.viewForm.hidden = !form.open;
    this.saveView.hidden = form.open;
    this.viewError.hidden = !form.error;
    this.viewError.textContent = form.error ? VIEW_NAME_REQUIRED : '';
    if (form.error) {
      this.viewName.setAttribute('aria-invalid', 'true');
      this.viewName.setAttribute('aria-describedby', this.viewError.id);
    } else {
      this.viewName.removeAttribute('aria-invalid');
      this.viewName.removeAttribute('aria-describedby');
    }
    this.viewNotice.hidden = form.notice === null;
    this.viewNotice.textContent = form.notice ?? '';

    for (const [priority, chip] of this.priorityChips) {
      const pressed = priority === null ? selection.priorities.length === 0 : selection.priorities.includes(priority);
      chip.setAttribute('aria-pressed', String(pressed));
    }
  }

  /** The lanes of the board, in their order, each with its seven columns; a lane without card is not shown. */
  private renderLanes(lanes: Exclude<Lanes, 'none'>, shown: ReadonlyMap<Column, readonly BoardCard[]>, page: CardState): void {
    const all = COLUMNS.flatMap((c) => shown.get(c)!);
    const keys = new Map<string, { label: string; count: number; rank: number; title: string }>();
    for (const { item } of all) {
      const key = laneKeyOf(item, lanes);
      const entry = keys.get(key) ?? this.laneOf(item, key, lanes);
      keys.set(key, { ...entry, count: entry.count + 1 });
    }
    const order = [...keys].sort(([ka, a], [kb, b]) => {
      if ((ka === '') !== (kb === '')) return ka === '' ? 1 : -1;
      if (lanes === 'client') return b.count - a.count || a.title.localeCompare(b.title, 'fr');
      return a.rank - b.rank || a.title.localeCompare(b.title, 'fr');
    });
    const sections = order.map(([key, entry]) => {
      let lane = this.lanes.get(`${lanes}\n${key}`);
      if (lane === undefined) {
        lane = this.laneNodes(this.client !== null && lanes === 'repository' && key !== '' ? key : null);
        this.lanes.set(`${lanes}\n${key}`, lane);
      }
      lane.label.textContent = entry.label;
      lane.label.className = lanes === 'repository' && key !== '' ? 'mono' : '';
      lane.count.textContent = String(entry.count);
      for (const [c, nodes] of lane.columns) {
        const cards = shown.get(c)!.filter((card) => laneKeyOf(card.item, lanes) === key);
        this.fillColumn(nodes, c, cards, cards.length, page, 'h5');
      }
      return lane.section;
    });
    const more = COLUMNS.flatMap((c) => {
      const view = this.board.current;
      if (view.kind !== 'ready') return [];
      const hidden = (view.value.totals.get(c) ?? 0) - (view.value.columns.get(c)?.length ?? 0);
      if (hidden <= 0 || !this.board.canShowMore(c)) return [];
      const button = h('button', { type: 'button', class: 'pos-chip' }, `${moreCards(Math.min(hidden, CARDS_PER_STEP))} en « ${COLUMN[c].label} »`);
      button.addEventListener('click', () => void this.board.showMore(c));
      return [button];
    });
    this.lanesEl.replaceChildren(...sections, ...(more.length > 0 ? [h('div', { class: 'more-lanes' }, ...more)] : []));
  }

  /** The label and the rank of the lane of `key`. */
  private laneOf(item: KanbanItem, key: string, lanes: Exclude<Lanes, 'none'>): { label: string; count: number; rank: number; title: string } {
    if (key === '') {
      return { label: NO_LANE_LABEL[lanes], count: 0, rank: Infinity, title: '' };
    }
    switch (lanes) {
      case 'client':
        return { label: key, count: 0, rank: 0, title: key };
      case 'repository':
        // on the page of a client, the owner is that of every lane: the name of the repository is enough
        return { label: this.client === null ? key : key.slice(key.indexOf('/') + 1), count: 0, rank: 0, title: key };
      case 'priority':
        return { label: key, count: 0, rank: PRIORITIES.indexOf(item.priority), title: key };
      case 'milestone': {
        const m = item.milestone!;
        return { label: milestoneTitle(m), count: 0, rank: m.dueOn?.getTime() ?? Infinity, title: m.title };
      }
    }
  }

  /** Replaces the children of `parent` only when `signature` differs from the one it was last built from. */
  private rebuild(name: string, signature: string, parent: Element, children: () => Node[]): void {
    if (this.built.get(name) !== signature) {
      this.built.set(name, signature);
      parent.replaceChildren(...children());
    }
  }

  /** The « Préparer le dépôt » element of `key` in `mode`, made once. */
  private preparation(key: string, repository: string, mode: 'button' | 'line' | 'when-not-ready'): HTMLElement {
    const id = `${key}\n${mode}`;
    let el = this.preparations.get(id);
    if (el === undefined) {
      el = h('nexus-repository-preparation', { repository, mode, class: 'preparation' });
      this.preparations.set(id, el);
    }
    return el;
  }

  /** The nodes of a lane; the lane of a repository on the page of a client says whether it is ready for the cycle. */
  private laneNodes(repository: string | null): LaneNodes {
    const label = h('span', {});
    const count = h('span', { class: 'count' });
    const columns = new Map(COLUMNS.map((c) => [c, this.columnNodes(c, 'h4')] as const));
    const board = h('div', { class: 'board lane-board' }, ...[...columns.values()].map((n) => n.section));
    const heading = h('h3', {}, label, ' ', count);
    const section = h('section', { class: 'lane' }, heading, ...(repository === null ? [] : [this.preparation(`lane\n${repository}`, repository, 'line')]), board);
    return { section, label, count, columns };
  }

  private columnNodes(c: Column, level: 'h3' | 'h4'): ColumnNodes {
    const count = h('span', { class: 'count' });
    const empty = h('p', { class: 'empty' }, EMPTY_COLUMN[c]);
    const list = h('div', { class: 'cards' });
    const more = h('button', { type: 'button', class: 'pos-chip more', hidden: '' });
    more.addEventListener('click', () => void this.board.showMore(c));
    const section = h('section', { class: 'column', 'data-column': c, 'aria-label': COLUMN[c].label },
      h(level, {}, h('span', { 'aria-hidden': 'true' }, COLUMN[c].glyph), ` ${COLUMN[c].label} `, count), empty, list, more);
    return { section, count, empty, list, more };
  }

  private fillColumn(nodes: ColumnNodes, c: Column, cards: readonly BoardCard[], count: number, page: CardState, title: 'h4' | 'h5'): void {
    nodes.count.textContent = String(count);
    nodes.empty.hidden = cards.length > 0;
    // ponytail: the content of a card is rebuilt at each render; keep the focus of a button if a screen reader needs it.
    keyed(
      nodes.list,
      cards,
      (card) => card.item.id,
      () => h('article', { class: 'pos-card card' }),
      (node, card) => {
        // the kept nodes of a card (its forms, its panel « Modifier ») leave the tree for an instant: their focus is put back
        const active = this.root.activeElement;
        const key = active instanceof HTMLElement && node.contains(active) ? focusKey(active) : null;
        node.replaceChildren(
          ...this.card(card, c, title, page.busy.has(card.item.id), page.launching.get(card.item.id), page.messages.get(card.item.id)),
        );
        if (active instanceof HTMLElement && active !== this.root.activeElement) {
          // a kept node gets its focus back; a rebuilt link or button gets it on its new node
          const target = node.contains(active) ? active : key === null ? undefined : [...node.querySelectorAll<HTMLElement>('a[href], button')].find((e) => focusKey(e) === key);
          target?.focus();
        }
      },
    );
  }

  private card(
    { item, lastRun, cause, runProgress, lastGateEvent }: BoardCard,
    column: Column,
    title: 'h4' | 'h5',
    busy: boolean,
    launching: BoardAction | undefined,
    message: string | undefined,
  ): Node[] {
    const page = { localWrites: localWrites(), repositories: this.edits.repositories };
    const offers = cardOffers(item, lastRun, page).filter(writable);
    const p = item.progress;
    const repository = item.repository ?? projectLabel(item.project, this.edits.repositories) ?? 'Sans projet';
    const m = item.milestone;
    const nodes: Node[] = [
      h(
        'p',
        { class: 'card-top' },
        h('span', { class: 'priority', 'data-priority': item.priority }, item.priority),
        item.client === null ? h('span', { class: 'repo' }, repository) : h('a', { class: 'repo', href: `client?owner=${encodeURIComponent(item.client)}` }, repository),
      ),
      h(title, { class: 'title' }, item.title),
      m === null
        ? h('p', { class: 'milestone none' }, 'Sans milestone')
        : h('p', { class: m.late ? 'milestone late' : 'milestone' }, milestoneTitle(m), ...(m.late ? [h('span', { class: 'late-mark' }, ' · en retard')] : [])),
      h('p', { class: 'last-run' }, ...this.lastRunLine(lastRun, cause, column, runProgress)),
    ];
    const active = runProgress !== null && column !== 'awaiting-answer' && lastRun.kind === 'listed' && (lastRun.status === 'pending' || lastRun.status === 'running');
    if (active && runProgress.stepsTotal !== null) {
      nodes.push(progressBar('Étapes du run', runProgress.stepsDone, runProgress.stepsTotal, stepsDoneText(runProgress.stepsDone, runProgress.stepsTotal)));
    }
    if (item.change !== null) {
      nodes.push(h('p', { class: 'change' }, item.change, ' ', h('a', { href: `change?item=${encodeURIComponent(item.id)}` }, 'Voir le change')));
    }
    const review = p?.known === true ? p.review : null;
    if (review !== null) {
      nodes.push(h('p', { class: 'message' }, reviewLine(review), ...(review.status === null ? [] : [' · ', h('span', { class: 'review-status' }, reviewStatusLabel(review.status))])));
    }
    if (item.blocked) {
      nodes.push(h('p', { class: 'stage' }, status(BLOCKED.glyph, BLOCKED.label, 'blocked')));
    }
    if (item.stoppedForBudget === true && item.project !== null) {
      nodes.push(h('p', { class: 'stage' }, status(STOPPED_FOR_BUDGET.glyph, STOPPED_FOR_BUDGET.label, 'stopped-for-budget'), ' ', h('a', { href: budgetHref(item.project) }, 'Voir le budget')));
    }
    nodes.push(...this.stage(item, lastRun, column));
    if (p?.known === true && p.tasks !== null) {
      const tasks = tasksLine(p.tasks.done, p.tasks.total);
      nodes.push(h('p', { class: 'message' }, tasks));
      const applying = active && runProgress.workflow === WORKFLOW_OF.apply;
      if ((column === 'in-progress' || applying) && p.tasks.total > 0) {
        nodes.push(progressBar('Tâches de tasks.md', p.tasks.done, p.tasks.total, tasks));
      }
    }
    if (p?.known === true) {
      const branches = [
        ...(p.draftingBranchUrl === null ? [] : [h('a', { href: p.draftingBranchUrl }, `docs/propose-${item.change ?? ''}`)]),
        ...(p.changeBranchUrl === null || p.changeBranch === null ? [] : [h('a', { href: p.changeBranchUrl }, p.changeBranch)]),
      ];
      if (branches.length > 0) {
        nodes.push(h('p', { class: 'message' }, 'Branches : ', ...branches.flatMap((b, i) => (i === 0 ? [b] : [', ', b]))));
      }
    }
    const pr = pullRequestUrl(item.repository, item.buildBranch?.pullRequest ?? null, forgeUrl());
    if (pr !== null) {
      nodes.push(h('p', { class: 'message' }, h('a', { href: pr, target: '_blank', rel: 'noopener' }, 'Voir la pull request')));
    }
    const merge = item.lastMerge ?? null;
    const failedMerge = merge === null ? null : mergeCause(merge, lastGateEvent);
    if (merge !== null && failedMerge !== null) {
      nodes.push(h('p', { class: 'message' }, failedMerge, ' ', h('a', { href: runHref(merge.run), 'aria-label': `Voir le run ${merge.run}` }, 'Voir le run')));
    }
    if (merge?.outcome === 'verified') {
      nodes.push(h('p', { class: 'message' }, advancePending(merge)));
    }
    if (offers.length > 0) {
      nodes.push(h('div', { class: 'actions' }, ...offers.flatMap((o) => this.offer(item, o, busy, launching === o.action))));
    }
    if (item.gated === true) {
      nodes.push(...this.gateHistory(item.id));
    }
    nodes.push(h('div', { class: 'plan-edit' }, ...this.plans.of(item)), ...this.edits.of(item, busy));
    if (message !== undefined) {
      nodes.push(h('p', { class: 'message err', role: 'alert' }, message));
      const paths = this.toolingPaths.get(item.id) ?? [];
      if (paths.length > 0) {
        nodes.push(h('ul', { class: 'tooling-paths' }, ...paths.map((path) => h('li', {}, path))));
      }
    }
    if (item.repository !== null && message !== undefined && this.notReady.has(item.id)) {
      nodes.push(this.preparation(`${item.id}\n${item.repository}`, item.repository, 'button'));
    } else if (item.repository !== null && offers.some((o) => o.action !== 'confirm' && o.enabled)) {
      nodes.push(this.preparation(`${item.id}\n${item.repository}`, item.repository, 'when-not-ready'));
    }
    return nodes;
  }

  /**
   * « Historique de la porte » and its list, kept between renders: a click reads the gate of the item and fills the list,
   * most recent first.
   */
  private gateHistory(id: string): Node[] {
    let list = this.histories.get(id);
    if (list === undefined) {
      list = h('ul', { class: 'gate-history' });
      this.histories.set(id, list);
    }
    const shown = list;
    const button = h('button', { type: 'button', class: 'pos-chip' }, 'Historique de la porte');
    button.addEventListener('click', () => {
      void this.board.gateHistory(id).then((read) => {
        shown.replaceChildren(
          ...(read.kind === 'read'
            ? gateHistoryLines(read.gate.events).map((line) => h('li', {}, line))
            : [h('li', { role: 'alert' }, GATE_HISTORY_UNREAD)]),
        );
      });
    });
    return [button, shown];
  }

  /**
   * The last run of a card by glyph and text; a run in « Réponse attendue » waits for an answer, it has not failed. A failed
   * or lost run says where it failed and why, when the server knows it, then links to the run with « Voir le run ».
   */
  private lastRunLine(lastRun: BoardCard['lastRun'], cause: RunCause | null, column: Column, progress: RunProgress | null): Child[] {
    if (column === 'awaiting-answer' && lastRun.kind !== 'none') {
      const open = REQUEST_STATUS.open;
      return [status(open.glyph, open.label, 'status-waiting'), ' ', h('a', { href: `runs/${lastRun.id}` }, `Run ${lastRun.id}`)];
    }
    if (cause !== null && lastRun.kind === 'listed' && (lastRun.status === 'failed' || lastRun.status === 'lost')) {
      return [
        status(STATUS[lastRun.status].glyph, failureLine(lastRun.status, cause), `status-${lastRun.status}`),
        ' ',
        h('a', { href: runHref(lastRun.id), 'aria-label': `Voir le run ${lastRun.id}` }, 'Voir le run'),
      ];
    }
    if (progress !== null && lastRun.kind === 'listed' && (lastRun.status === 'pending' || lastRun.status === 'running')) {
      const at = progress.startedAt.toISOString();
      return [
        status(STATUS[lastRun.status].glyph, runStepLine(progress), `status-${lastRun.status}`),
        ' · ',
        h('time', { datetime: at, 'data-since': '' }, runningSince(progress.startedAt, services().clock.now())),
        ' ',
        h('a', { href: runHref(lastRun.id) }, `Run ${lastRun.id}`),
      ];
    }
    return lastRunView(lastRun);
  }

  /** The stage of the card and its line, as text. */
  private stage(item: BacklogItem, lastRun: BoardCard['lastRun'], column: Column): Node[] {
    const p = item.progress;
    const line = (label: string, ...rest: Child[]): Node[] => [h('p', { class: 'stage' }, label), ...rest.map((r) => h('p', { class: 'message' }, r))];
    if (p === null) {
      return [];
    }
    if (!p.known) {
      return line(STAGE.unknown, progressReason(p.reason, item));
    }
    if (pullRequestToOpen(item, lastRun)) {
      return line(STAGE['pull-request-to-open'], stageLine('pull-request-to-open', item));
    }
    if (archiveStageOf(p) === 'to-merge') {
      return line(STAGE['archive-to-merge'], stageLine('archive-to-merge', item));
    }
    if (column !== 'design') {
      return [];
    }
    const design = designStageOf(p);
    switch (design) {
      case 'draft':
        return line(STAGE.draft);
      case 'accepted-on-branch':
      case 'accepted':
        return line(STAGE[design], stageLine(design, item));
      default:
        return [];
    }
  }

  /**
   * A button of the card, the estimate after a launching one, the reason after a disabled one. While its start request waits
   * and the first run of the repository of the card prepares its cluster project, the button says so.
   */
  private offer(item: BacklogItem, offer: ActionOffer, busy: boolean, launching: boolean): Node[] {
    const { action } = offer;
    if (action === 'answer') {
      const el = h('button', { type: 'button', class: 'pos-button primary', 'data-opens-discussion': item.id }, ...iconLabel(ACTION_ICON.answer, ANSWER));
      el.addEventListener('click', () => this.openDiscussion(item.id));
      return [el];
    }
    const preparing = launching && needsProjectPreparation(item.project, this.edits.repositories);
    const el = h('button', { type: 'button', class: offer.primary ? 'pos-button primary' : 'pos-chip' }, ...iconLabel(ACTION_ICON[action], preparing ? PREPARING_PROJECT : actionLabel(action)));
    if (preparing) {
      el.setAttribute('aria-busy', 'true');
    }
    if (action === 'revise') el.dataset['opensDiscussion'] = item.id;
    el.disabled = busy || !offer.enabled;
    el.addEventListener('click', () => void this.act(item, action));
    const row = action === 'confirm' ? el : h('div', { class: 'offer' }, el, this.estimate(item, action));
    return offer.reason === null ? [row] : [row, h('p', { class: 'message' }, disabledReason(offer.reason, offer, item))];
  }

  /** `NO_ESTIMATE` at once, replaced by the estimate of the workflow once read. */
  private estimate(item: BacklogItem, action: RunAction): HTMLElement {
    const el = h('span', { class: 'estimate' }, NO_ESTIMATE);
    if (item.project !== null) {
      void this.board.estimate(item.project, WORKFLOW_OF[action]).then((e) => (el.textContent = formatEstimate(e)));
    }
    return el;
  }

  private async act(item: BacklogItem, action: Exclude<BoardAction, 'answer'>): Promise<void> {
    if (action === 'revise') {
      this.openDiscussion(item.id);
      return;
    }
    this.setBusy(item.id, true);
    if (action === 'confirm') {
      const outcome = await this.board.confirm(item.id);
      this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    } else {
      this.setLaunching(item.id, action);
      const outcome = await this.board.launch(item, action);
      this.notReady.delete(item.id);
      if (outcome.kind === 'not-started' && PREPARABLE_REFUSALS.has(outcome.refusal?.code ?? '')) {
        this.notReady.add(item.id); // read with the message, which the next line sets and which renders the card
      }
      this.setMessage(item.id, launchMessage(action, outcome, item), outcome.kind === 'failed' && outcome.reason === 'tooling-changed' ? outcome.paths : []);
      this.setLaunching(item.id, null);
    }
    this.setBusy(item.id, false);
  }

  private async assign(item: BacklogItem, project: string): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.assignProject(item.id, project);
    this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    this.setBusy(item.id, false);
  }

  /** Shows the new priority at once; a failure puts the former one back and says so on the card. */
  private async setPriority(item: KanbanItem, priority: Priority): Promise<void> {
    const outcome = await this.board.setPriority(item.id, priority);
    this.setMessage(item.id, outcome.kind === 'failed' ? planFailure('priority', outcome.reason, item.priority) : null);
  }

  private async setMilestone(item: KanbanItem, milestone: Milestone | null): Promise<void> {
    const outcome = await this.board.setMilestone(item.id, milestone);
    const shown = item.milestone === null ? 'Sans milestone' : milestoneTitle(item.milestone);
    this.setMessage(item.id, outcome.kind === 'failed' ? planFailure('milestone', outcome.reason, shown) : null);
  }

  private async close(item: BacklogItem, reason: string): Promise<void> {
    this.setBusy(item.id, true);
    const outcome = await this.board.close(item.id, reason);
    this.setMessage(item.id, outcome.kind === 'failed' ? backlogFailure(outcome.reason, item.change) : null);
    this.setBusy(item.id, false);
  }

  private async revise(item: BacklogItem, request: string): Promise<void> {
    this.setBusy(item.id, true);
    this.setLaunching(item.id, 'revise');
    this.setMessage(item.id, launchMessage('revise', await this.board.launch(item, 'revise', request), item));
    this.setLaunching(item.id, null);
    this.setBusy(item.id, false);
  }

  private setBusy(id: string, busy: boolean): void {
    this.busy$.next(toggled(this.busy$.value, id, busy));
  }

  private setLaunching(id: string, action: BoardAction | null): void {
    const next = new Map(this.launching$.value);
    if (action === null) next.delete(id);
    else next.set(id, action);
    this.launching$.next(next);
  }

  /** Sets the message of a card, and the tooling paths listed under it; any other message lists none. */
  private setMessage(id: string, message: string | null, paths: readonly string[] = []): void {
    this.toolingPaths.set(id, paths); // read with the message, which the render below shows
    const next = new Map(this.messages$.value);
    if (message === null) next.delete(id);
    else next.set(id, message);
    this.messages$.next(next);
  }
}

const toggled = (set: ReadonlySet<string>, id: string, on: boolean): ReadonlySet<string> => {
  const next = new Set(set);
  if (on) next.add(id);
  else next.delete(id);
  return next;
};

/** The branch « Fusionner » posts: the build branch of the change, else its drafting branch. */
const mergedBranchOf = (item: BacklogItem): string =>
  (item.progress?.known === true ? item.progress.changeBranch : null) ?? `docs/propose-${item.change ?? ''}`;

/** The message of a launch on its card, or null once the run started. */
function launchMessage(action: BoardAction, outcome: LaunchOutcome, item: BacklogItem): string | null {
  switch (outcome.kind) {
    case 'started':
      return null;
    case 'not-started':
      return launchNotStarted(action, outcome.refusal);
    case 'run-active':
      return RUN_ACTIVE;
    case 'failed':
      switch (outcome.reason) {
        case 'nothing-to-merge':
          return NOTHING_TO_MERGE;
        case 'tooling-changed':
          return toolingChanged(mergedBranchOf(item));
        case 'not-an-acceptor':
          return NOT_AN_ACCEPTOR;
        default:
          return backlogFailure(outcome.reason, item.change);
      }
  }
}
