import {
  asyncScheduler,
  BehaviorSubject,
  debounceTime,
  distinctUntilChanged,
  EMPTY,
  filter,
  firstValueFrom,
  merge,
  share,
  switchMap,
  tap,
  throttleTime,
  timer,
  type Observable,
  type Subscription,
} from 'rxjs';
import { draftingRequestOf, isActive, lastRunOf, type BacklogItem, type Gate, type GateEvent, type LastRun, type Priority } from '../domain/backlog';
import { COLUMNS, columnOf, revisionOf, WORKFLOW_OF, type Column, type RunAction } from '../domain/board';
import { NO_FILTER, type ClientCount, type KanbanBoard, type KanbanCard, type KanbanFilter, type KanbanItem, type Milestone, type RunCause, type RunProgress } from '../domain/kanban';
import { backlogFailureOf, editItem, type BacklogEvent, type BacklogFailure, type BacklogFeed, type BacklogGateway, type ConfirmOutcome, type DraftOutcome, type DraftSpec, type EditOutcome } from './backlog';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { KanbanGateway, MilestoneList } from './kanban';
import type { Clock } from './ports';
import { REFRESH_DEBOUNCE_MS } from './requests';
import type { View } from './usecases';

export interface BoardCard {
  readonly item: KanbanItem;
  readonly lastRun: LastRun;
  readonly column: Column;
  /** Why the last run failed, as the server read it; null for any other run. */
  readonly cause: RunCause | null;
  /** Where the last run stands while it is pending or running; null for any other run. */
  readonly runProgress: RunProgress | null;
  /** The last gate event of a gated card whose last merge is `main_moved` or `run_failed` with no active run; null otherwise. */
  readonly lastGateEvent: GateEvent | null;
}

export interface BoardView {
  /** The cards shown in each column, in the order of the server. */
  readonly columns: ReadonlyMap<Column, readonly BoardCard[]>;
  /** The cards of each column under the filter, shown or not. */
  readonly totals: ReadonlyMap<Column, number>;
  /** The cards of each client under every filter but the clients. */
  readonly clients: readonly ClientCount[];
}

/** Cards a column shows at first, and how many more each « more » adds. */
export const CARDS_PER_STEP = 20;
/** The most cards the server serves a column (`perColumn` of api/openapi.yaml). */
export const MAX_PER_COLUMN = 200;

/** Median cost of the last completed runs of a workflow on a project: `median` is null when `runs` is 0. */
export interface Estimate {
  readonly runs: number;
  readonly median: { readonly totalMicros: number; readonly tokens: number } | null;
}

export interface EstimateGateway {
  estimate(project: string, workflow: string): Observable<Estimate>;
}

/**
 * 409 `nothing_to_merge`: no branch of the item waits for a merge. 409 `tooling_changed`: the branch changes the tooling paths
 * `paths`. 403 `not_an_acceptor`: the author cannot move main of the gated project.
 */
export type LaunchOutcome =
  | DraftOutcome
  | { readonly kind: 'run-active' }
  | { readonly kind: 'failed'; readonly reason: 'nothing-to-merge' | 'not-an-acceptor' }
  | { readonly kind: 'failed'; readonly reason: 'tooling-changed'; readonly paths: readonly string[] };

export type GateHistoryOutcome = { readonly kind: 'read'; readonly gate: Gate } | { readonly kind: 'failed'; readonly reason: BacklogFailure };

/** Whether the board reads the gate of a card: a gated card whose last merge needs the last gate event to say why, with no active run. */
const needsGate = (card: BoardCard): boolean =>
  card.item.gated === true &&
  (card.item.lastMerge?.outcome === 'main_moved' || card.item.lastMerge?.outcome === 'run_failed') &&
  !isActive(card.lastRun);

/** The shortest time between two reads of the board that step events ask for: the counts of steps follow at this pace. */
export const STEP_READ_MS = 5_000;

type StepEvent = Extract<BacklogEvent, { type: 'step' }>;

/** The card after a step event of its run: the step it runs, and one more step ended, within the total. */
function stepped(card: BoardCard, e: StepEvent): BoardCard {
  const p = card.runProgress;
  if (p === null) {
    return card;
  }
  if (e.status === 'running') {
    const lastRun: LastRun = card.lastRun.kind === 'listed' && card.lastRun.status === 'pending' ? { ...card.lastRun, status: 'running' } : card.lastRun;
    return { ...card, lastRun, runProgress: { ...p, currentStep: e.step } };
  }
  if (e.status === 'pending') {
    return card;
  }
  const stepsDone = p.stepsTotal === null ? p.stepsDone + 1 : Math.min(p.stepsDone + 1, p.stepsTotal);
  return { ...card, runProgress: { ...p, stepsDone, currentStep: p.currentStep === e.step ? null : p.currentStep } };
}

/** How often a visible page reads the items, so that a merge made by hand on the forge shows without an event. */
export const BOARD_POLL_MS = 60_000;

/**
 * Right after a restart of the dashboard, a board read can lack the runs or the progress it has not read yet. The page reads
 * again after `BOARD_RETRY_MS`, `BOARD_RETRIES` times at most, until a read is complete.
 */
export const BOARD_RETRY_MS = 5_000;
export const BOARD_RETRIES = 3;

/** Whether a read lacks a run the server lists or a progress the forge gives. */
function incomplete(board: KanbanBoard): boolean {
  return board.columns.some((c) =>
    c.cards.some((card) => card.lastRun?.status === null || (card.item.progress?.known === false && card.item.progress.reason === 'forge-unavailable')),
  );
}

/** Whether the page is visible: emits the current visibility at subscription, then each change. */
export interface PageVisibility {
  readonly visible$: Observable<boolean>;
}

/** Why a change of the priority or the milestone of a card was not saved. */
export type PlanFailure = 'unreachable' | 'rejected' | 'cross-site' | 'item-not-found' | 'milestone-unknown';

export type PlanOutcome = { readonly kind: 'done' } | { readonly kind: 'failed'; readonly reason: PlanFailure };

const PLAN_FAILURE_OF_CODE: ReadonlyMap<string | null, PlanFailure> = new Map([
  ['cross_site_request', 'cross-site'],
  ['item_not_found', 'item-not-found'],
  ['milestone_unknown', 'milestone-unknown'],
]);

function planFailureOf(error: unknown): PlanFailure {
  if (error instanceof GatewayRejectedError) {
    return PLAN_FAILURE_OF_CODE.get(error.code) ?? 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // programming error: it rises
}

/** The priority and the milestone of a card, the two fields its « Modifier » changes. */
type Plan = Partial<Pick<KanbanItem, 'priority' | 'milestone'>>;

const samePlan = (item: KanbanItem, plan: Plan): boolean =>
  (plan.priority === undefined || item.priority === plan.priority) &&
  (plan.milestone === undefined || (item.milestone?.id ?? null) === (plan.milestone?.id ?? null));

/** Moves a card into `column` at the end of its list, out of the column it was in. */
const moved = (view: BoardView, card: BoardCard): BoardView => {
  const columns = new Map(view.columns);
  const totals = new Map(view.totals);
  for (const [column, cards] of view.columns) {
    if (cards.some((c) => c.item.id === card.item.id)) {
      columns.set(column, cards.filter((c) => c.item.id !== card.item.id));
      totals.set(column, (totals.get(column) ?? 1) - 1);
    }
  }
  columns.set(card.column, [...(columns.get(card.column) ?? []), card]);
  totals.set(card.column, (totals.get(card.column) ?? 0) + 1);
  return { ...view, columns, totals };
};

/** Holds the cards of the kanban board, by column, under a filter, and launches the workflows of their actions. */
export class ChangeBoard {
  private readonly subject = new BehaviorSubject<View<BoardView>>({ kind: 'loading' });
  /** Launch time of each run started by this board, for the grace period of `lastRunOf`. */
  private readonly launches = new Map<string, Date>();
  /** One read per project and workflow for the life of the board; a failed read is forgotten. */
  private readonly estimates = new Map<string, Promise<Estimate | null>>();
  private filter: KanbanFilter = NO_FILTER;
  /** The cards each column shows; a column absent shows `CARDS_PER_STEP`. */
  private limits = new Map<Column, number>();
  /** The number of the last read: a read that answers after a later one is dropped. */
  private reads = 0;
  /** The reads again left after an incomplete read, and the one waiting. */
  private retriesLeft = BOARD_RETRIES;
  private retry: ReturnType<typeof setTimeout> | null = null;
  /** One read of the milestones per repository for the life of the board; a failed read is forgotten. */
  private readonly milestoneLists = new Map<string, Promise<MilestoneList | null>>();

  constructor(
    private readonly gateway: BacklogGateway,
    private readonly kanban: KanbanGateway,
    private readonly estimateGateway: EstimateGateway,
    private readonly clock: Clock,
  ) {}

  state$(): Observable<View<BoardView>> {
    return this.subject.asObservable();
  }

  get current(): View<BoardView> {
    return this.subject.value;
  }

  /**
   * Reads again on each burst of item and run events, every `BOARD_POLL_MS` while the page is visible, and once when it
   * becomes visible again. A step event changes the card of its run at once, then asks for a read of the counts, at most
   * one per `STEP_READ_MS`.
   */
  follow(feed: BacklogFeed, visibility: PageVisibility): Subscription {
    const polls = visibility.visible$.pipe(
      distinctUntilChanged(),
      switchMap((visible) => (visible ? timer(0, BOARD_POLL_MS) : EMPTY)),
    );
    const events = feed.changes().pipe(share());
    const steps = events.pipe(
      filter((e): e is StepEvent => e.type === 'step'),
      tap((e) => this.applyStep(e)),
      throttleTime(STEP_READ_MS, asyncScheduler, { leading: true, trailing: true }),
    );
    const others = merge(events.pipe(filter((e) => e.type !== 'step')), polls).pipe(debounceTime(REFRESH_DEBOUNCE_MS));
    return merge(others, steps).subscribe(() => void this.refresh());
  }

  /** Writes a step event on the card of its run, in place: the card keeps its node, its column and its focus. */
  private applyStep(e: StepEvent): void {
    const view = this.current;
    if (view.kind !== 'ready') {
      return;
    }
    let changed = false;
    const columns = new Map(
      [...view.value.columns].map(([c, cards]) => [
        c,
        cards.map((card) => {
          if (card.lastRun.kind === 'none' || card.lastRun.id !== e.runId) return card;
          const next = stepped(card, e);
          changed ||= next !== card;
          return next;
        }),
      ]),
    );
    if (changed) {
      this.subject.next({ kind: 'ready', value: { ...view.value, columns } });
    }
  }

  /** Reads the board under `filter`, each column back to its first `CARDS_PER_STEP` cards. */
  select(filter: KanbanFilter): Promise<void> {
    this.filter = filter;
    this.limits = new Map();
    return this.refresh();
  }

  /** Whether a column can show more cards than it does, within what the server serves. */
  canShowMore(column: Column): boolean {
    return this.limitOf(column) < MAX_PER_COLUMN;
  }

  /** Reads the board again with `CARDS_PER_STEP` more cards in `column`. */
  showMore(column: Column): Promise<void> {
    this.limits.set(column, Math.min(this.limitOf(column) + CARDS_PER_STEP, MAX_PER_COLUMN));
    return this.refresh();
  }

  /** Reads the board under the filter. The cards already shown stay in place when the read fails. */
  async refresh(): Promise<void> {
    const read = ++this.reads;
    try {
      const board = await firstValueFrom(this.kanban.board(this.filter, Math.max(CARDS_PER_STEP, ...this.limits.values())));
      const view = await this.withGates(this.viewOf(board));
      if (read === this.reads) {
        this.subject.next({ kind: 'ready', value: view });
        this.retryIf(incomplete(board));
      }
    } catch (error) {
      const reason = backlogFailureOf(error);
      if (read === this.reads && this.current.kind !== 'ready') {
        this.subject.next({ kind: 'failed', reason: reason === 'unreachable' ? 'unreachable' : 'rejected' });
        this.retryIf(true);
      }
    }
  }

  /** The view with the last gate event of each card that needs it; a gate that cannot be read leaves the card without one. */
  private async withGates(view: BoardView): Promise<BoardView> {
    const events = new Map<string, GateEvent | null>();
    await Promise.all(
      [...view.columns.values()].flat().filter(needsGate).map(async (card) => {
        const read = await this.gateHistory(card.item.id);
        events.set(card.item.id, read.kind === 'read' ? (read.gate.events.at(-1) ?? null) : null);
      }),
    );
    if (events.size === 0) {
      return view;
    }
    const columns = new Map([...view.columns].map(([c, cards]) => [c, cards.map((card) => (events.has(card.item.id) ? { ...card, lastGateEvent: events.get(card.item.id) ?? null } : card))]));
    return { ...view, columns };
  }

  /** Reads the gate of an item, for « Historique de la porte ». */
  async gateHistory(id: string): Promise<GateHistoryOutcome> {
    try {
      return { kind: 'read', gate: await firstValueFrom(this.gateway.getGate(id)) };
    } catch (error) {
      return { kind: 'failed', reason: backlogFailureOf(error) };
    }
  }

  /** Reads again in `BOARD_RETRY_MS` after an incomplete read, while retries are left; a complete read resets them. */
  private retryIf(needed: boolean): void {
    if (!needed) {
      this.retriesLeft = BOARD_RETRIES;
      return;
    }
    if (this.retry !== null || this.retriesLeft === 0) {
      return;
    }
    this.retriesLeft--;
    this.retry = setTimeout(() => {
      this.retry = null;
      void this.refresh();
    }, BOARD_RETRY_MS);
  }

  private limitOf(column: Column): number {
    return this.limits.get(column) ?? CARDS_PER_STEP;
  }

  /**
   * The view of a board read: each column cut to its limit. A run this board launched that the server does not list yet
   * counts as launched during the grace period of `lastRunOf`, and moves its card where `columnOf` places it.
   */
  private viewOf(board: KanbanBoard): BoardView {
    const now = this.clock.now();
    const lastRun = (run: KanbanCard['lastRun']): LastRun =>
      run === null ? { kind: 'none' } : lastRunOf(run.id, run.status ?? 'not-found', this.launches.get(run.id) ?? null, now);
    const read = new Map(board.columns.map((c) => [c.id, c]));
    let view: BoardView = {
      columns: new Map(
        COLUMNS.map((id) => [id, (read.get(id)?.cards ?? []).slice(0, this.limitOf(id)).map((card): BoardCard => ({ item: card.item, column: id, lastRun: lastRun(card.lastRun), cause: card.lastRun?.cause ?? null, runProgress: card.lastRun?.progress ?? null, lastGateEvent: null }))]),
      ),
      totals: new Map(COLUMNS.map((id) => [id, read.get(id)?.total ?? 0])),
      clients: board.clients,
    };
    for (const card of [...view.columns.values()].flat()) {
      if (card.lastRun.kind === 'launched') {
        const column = columnOf(card.item, card.lastRun);
        if (column !== card.column) {
          view = moved(view, { ...card, column });
        }
      }
    }
    return view;
  }

  /** The estimate of a launch, or null when it cannot be read: the next call reads it again. */
  estimate(project: string, workflow: string): Promise<Estimate | null> {
    const key = `${project}\n${workflow}`;
    let read = this.estimates.get(key);
    if (read === undefined) {
      read = firstValueFrom(this.estimateGateway.estimate(project, workflow)).catch(() => {
        this.estimates.delete(key); // replaced by null: the card shows « Pas encore d'estimation »
        return null;
      });
      this.estimates.set(key, read);
    }
    return read;
  }

  /** The milestones of a repository, `owner/repo`, or null when they cannot be read: the next call reads them again. */
  milestones(repository: string): Promise<MilestoneList | null> {
    let read = this.milestoneLists.get(repository);
    if (read === undefined) {
      read = firstValueFrom(this.kanban.milestones(repository)).then((list) => {
        if (list.state === 'unavailable') this.milestoneLists.delete(repository); // the forge may answer at the next call
        return list;
      }, (error: unknown) => {
        planFailureOf(error); // a programming error rises; a failed read is replaced by null
        this.milestoneLists.delete(repository);
        return null;
      });
      this.milestoneLists.set(repository, read);
    }
    return read;
  }

  /** Shows the new priority of a card at once, sends it, then reads the board again; a failure puts the priority back. */
  setPriority(id: string, priority: Priority): Promise<PlanOutcome> {
    return this.plan(id, { priority }, () => this.kanban.setPriority(id, priority));
  }

  /**
   * Same as `setPriority` for the milestone; null detaches the card from its milestone. A milestone the repository no longer
   * holds makes the next `milestones` read the repository again.
   */
  async setMilestone(id: string, milestone: Milestone | null): Promise<PlanOutcome> {
    const repository = this.itemOf(id)?.repository ?? null;
    const outcome = await this.plan(id, { milestone }, () => this.kanban.setMilestone(id, milestone?.id ?? null));
    if (outcome.kind === 'failed' && outcome.reason === 'milestone-unknown' && repository !== null) {
      this.milestoneLists.delete(repository);
    }
    return outcome;
  }

  private async plan(id: string, plan: Plan, write: () => Observable<KanbanItem>): Promise<PlanOutcome> {
    const before = this.itemOf(id);
    this.patchItem(id, () => true, plan);
    try {
      await firstValueFrom(write());
    } catch (error) {
      if (before !== undefined) {
        // only while the card still shows this change: a later change of the same card stays
        const back: Plan = {
          ...(plan.priority === undefined ? {} : { priority: before.priority }),
          ...(plan.milestone === undefined ? {} : { milestone: before.milestone }),
        };
        this.patchItem(id, (item) => samePlan(item, plan), back);
      }
      const reason = planFailureOf(error);
      await this.refresh();
      return { kind: 'failed', reason };
    }
    await this.refresh();
    return { kind: 'done' };
  }

  private itemOf(id: string): KanbanItem | undefined {
    const view = this.current;
    return view.kind === 'ready' ? [...view.value.columns.values()].flat().find((c) => c.item.id === id)?.item : undefined;
  }

  /** Writes `plan` on the card of `id` where `when` holds, in place: the card keeps its column until the board is read again. */
  private patchItem(id: string, when: (item: KanbanItem) => boolean, plan: Plan): void {
    const view = this.current;
    if (view.kind !== 'ready') {
      return;
    }
    const columns = new Map(
      [...view.value.columns].map(([c, cards]) => [c, cards.map((card) => (card.item.id === id && when(card.item) ? { ...card, item: { ...card.item, ...plan } } : card))]),
    );
    this.subject.next({ kind: 'ready', value: { ...view.value, columns } });
  }

  /** Confirms an accepted change (« Prêt »), then reads the items again. */
  async confirm(id: string): Promise<ConfirmOutcome> {
    try {
      const item = await firstValueFrom(this.gateway.confirm(id));
      await this.refresh();
      return { kind: 'confirmed', item };
    } catch (error) {
      return { kind: 'failed', reason: backlogFailureOf(error) };
    }
  }

  assignProject(id: string, project: string): Promise<EditOutcome> {
    return editItem(this.gateway.assignProject(id, project), () => this.refresh());
  }

  close(id: string, reason: string): Promise<EditOutcome> {
    return editItem(this.gateway.close(id, reason), () => this.refresh());
  }

  /**
   * Starts the workflow of the action; `merge` posts the merge route of the item, which picks its branch. The card shows the
   * run as launched at once, then the items are read again.
   */
  async launch(item: BacklogItem, action: RunAction, request = ''): Promise<LaunchOutcome> {
    const inputs: Record<string, string> = { change: item.change ?? '' };
    let workflow: string = WORKFLOW_OF[action];
    if (action === 'draft') {
      inputs.request = draftingRequestOf(item);
    } else if (action === 'revise' && revisionOf(item.progress) === 'resolve') {
      workflow = 'openspec-tdd/flow-resolve';
      inputs.findings = 'blocking';
      if (request.trim() !== '') {
        inputs.fixes = request.trim();
      }
    } else if (action === 'revise') {
      inputs.request = request.trim();
    }
    const spec: DraftSpec = { project: item.project ?? '', workflow, inputs };
    try {
      const runId = await firstValueFrom(action === 'merge' ? this.gateway.merge(item.id) : this.gateway.start(item.id, spec));
      this.launches.set(runId, this.clock.now());
      this.showLaunched(item, runId);
      await this.refresh();
      return { kind: 'started', runId };
    } catch (error) {
      if (error instanceof GatewayRejectedError && error.code === 'run_not_started') {
        return { kind: 'not-started', refusal: error.refusal };
      }
      if (error instanceof GatewayRejectedError && (error.code === 'budget_unreadable' || error.code === 'budget_exhausted') && error.refusal !== null) {
        // The operator refused the run for the budget of the project: its title and hint say what to change.
        return { kind: 'not-started', refusal: error.refusal };
      }
      if (error instanceof GatewayRejectedError && error.code === 'run_active') {
        await this.refresh();
        return { kind: 'run-active' };
      }
      if (error instanceof GatewayRejectedError && error.code === 'nothing_to_merge') {
        return { kind: 'failed', reason: 'nothing-to-merge' };
      }
      if (error instanceof GatewayRejectedError && error.code === 'tooling_changed') {
        return { kind: 'failed', reason: 'tooling-changed', paths: error.paths };
      }
      if (error instanceof GatewayRejectedError && error.code === 'not_an_acceptor') {
        return { kind: 'failed', reason: 'not-an-acceptor' };
      }
      return { kind: 'failed', reason: backlogFailureOf(error) };
    }
  }

  private showLaunched(item: BacklogItem, runId: string): void {
    const view = this.current;
    if (view.kind !== 'ready') {
      return;
    }
    const shown = [...view.value.columns.values()].flat().find((c) => c.item.id === item.id);
    if (shown === undefined) {
      return;
    }
    const launchedItem = { ...shown.item, runs: [...shown.item.runs, runId] };
    const lastRun: LastRun = { kind: 'launched', id: runId };
    const launched: BoardCard = { item: launchedItem, lastRun, column: columnOf(launchedItem, lastRun), cause: null, runProgress: null, lastGateEvent: null };
    const next = launched.column === shown.column
      ? { ...view.value, columns: new Map([...view.value.columns].map(([c, cards]) => [c, cards.map((x) => (x.item.id === item.id ? launched : x))])) }
      : moved(view.value, launched);
    this.subject.next({ kind: 'ready', value: next });
  }
}
