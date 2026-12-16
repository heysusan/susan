import { BehaviorSubject, debounceTime, filter, firstValueFrom, type Observable, type Subscription } from 'rxjs';
import { backlogOrder, draftingRequestOf, lastRunOf, type BacklogItem, type Gate, type LastRun, type Priority } from '../domain/backlog';
import type { RunStatus, StepStatus } from '../domain/run';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError, type OperatorRefusal } from './errors';
import type { Clock, RunsGateway } from './ports';
import { REFRESH_DEBOUNCE_MS } from './requests';
import type { View } from './usecases';

export const DRAFTING_WORKFLOW = 'openspec-tdd/flow-propose';

export interface Idea {
  readonly title: string;
  readonly description: string;
  readonly project: string;
  readonly priority: Priority;
  readonly change: string;
}

export interface DraftSpec {
  readonly project: string;
  readonly workflow: string;
  readonly inputs: Readonly<Record<string, string>>;
}

/** Reading and writing the items. Each stream emits once then completes, or raises an error of `errors.ts`. */
export interface BacklogGateway {
  list(): Observable<readonly BacklogItem[]>;
  create(idea: Idea): Observable<BacklogItem>;
  confirm(id: string): Observable<BacklogItem>;
  /** Gives a project to an item that has none. */
  assignProject(id: string, project: string): Observable<BacklogItem>;
  /** Closes an item; an empty reason is left out. */
  close(id: string, reason: string): Observable<BacklogItem>;
  start(id: string, spec: DraftSpec): Observable<string>;
  /** Starts the merge run of the branch of the item that waits for a merge; gives the run identifier. */
  merge(id: string): Observable<string>;
  /** Reads whether the project of the item is gated, and the gate events of its change in append order. */
  getGate(id: string): Observable<Gate>;
}

/** An item changed, a run started or finished, or a step of a run changed. */
export type BacklogEvent =
  | { readonly type: 'item' }
  | { readonly type: 'run'; readonly runId: string }
  | { readonly type: 'step'; readonly runId: string; readonly step: string; readonly status: StepStatus };

/** What changes on the items and their runs, in real time. Each event asks for a new read. */
export interface BacklogFeed {
  changes(): Observable<BacklogEvent>;
}

export interface BacklogCard {
  readonly item: BacklogItem;
  readonly lastRun: LastRun;
}

export interface BacklogView {
  readonly cards: readonly BacklogCard[];
  readonly takenChanges: ReadonlySet<string>;
}

export type BacklogFailure =
  | 'unreachable'
  | 'rejected'
  | 'cross-site'
  | 'item-not-found'
  | 'change-missing'
  | 'change-not-valid'
  | 'not-in-backlog'
  | 'no-forge-repository'
  | 'project-already-set'
  | 'item-closed';

export type CaptureOutcome = { readonly kind: 'captured'; readonly item: BacklogItem } | { readonly kind: 'failed'; readonly reason: BacklogFailure };

export type ConfirmOutcome = { readonly kind: 'confirmed'; readonly item: BacklogItem } | { readonly kind: 'failed'; readonly reason: BacklogFailure };

export type EditOutcome = { readonly kind: 'done' } | { readonly kind: 'failed'; readonly reason: BacklogFailure };

/** Sends an edit of an item, then reads the items again so that the card shows it. */
export async function editItem(write: Observable<BacklogItem>, refresh: () => Promise<void>): Promise<EditOutcome> {
  try {
    await firstValueFrom(write);
  } catch (error) {
    return { kind: 'failed', reason: backlogFailureOf(error) };
  }
  await refresh();
  return { kind: 'done' };
}

export type DraftOutcome =
  | { readonly kind: 'started'; readonly runId: string }
  | { readonly kind: 'not-started'; readonly refusal: OperatorRefusal | null }
  | { readonly kind: 'failed'; readonly reason: BacklogFailure };

const FAILURE_OF_CODE: ReadonlyMap<string | null, BacklogFailure> = new Map([
  ['cross_site_request', 'cross-site'],
  ['item_not_found', 'item-not-found'],
  ['change_missing', 'change-missing'],
  ['change_not_valid', 'change-not-valid'],
  ['not_in_backlog', 'not-in-backlog'],
  ['no_forge_repository', 'no-forge-repository'],
  ['project_already_set', 'project-already-set'],
  ['item_closed', 'item-closed'],
]);

export function backlogFailureOf(error: unknown): BacklogFailure {
  if (error instanceof GatewayRejectedError) {
    return FAILURE_OF_CODE.get(error.code) ?? 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // programming error: it rises
}

const shown = (item: BacklogItem): boolean => item.type === 'Task' && (item.status === 'backlog' || item.status === 'ready');

/** Holds the backlog cards (« Idées ») and applies capture, confirmation and drafting. */
export class BacklogBoard {
  private readonly subject = new BehaviorSubject<View<BacklogView>>({ kind: 'loading' });
  /** Launch time of each run started by this board, for the grace period of `lastRunOf`. */
  private readonly launches = new Map<string, Date>();

  constructor(
    private readonly gateway: BacklogGateway,
    private readonly runs: RunsGateway,
    private readonly clock: Clock,
  ) {}

  state$(): Observable<View<BacklogView>> {
    return this.subject.asObservable();
  }

  get current(): View<BacklogView> {
    return this.subject.value;
  }

  /** Reads again on every item and run event (not on a step), a run launched from another page included. The read stays the source of truth. */
  follow(feed: BacklogFeed): Subscription {
    return feed
      .changes()
      .pipe(
        filter((e) => e.type !== 'step'), // a step changes no card of the backlog
        debounceTime(REFRESH_DEBOUNCE_MS),
      )
      .subscribe(() => void this.refresh());
  }

  /** Reads the items and the last run of each card. The cards already shown stay in place when the read fails. */
  async refresh(): Promise<void> {
    try {
      const items = await firstValueFrom(this.gateway.list());
      const cards = await Promise.all(
        items
          .filter(shown)
          .sort(backlogOrder)
          .map(async (item) => ({ item, lastRun: await this.lastRun(item) })),
      );
      const takenChanges = new Set(items.flatMap((i) => (i.change === null ? [] : [i.change])));
      this.subject.next({ kind: 'ready', value: { cards, takenChanges } });
    } catch (error) {
      const reason = backlogFailureOf(error);
      if (this.current.kind !== 'ready') {
        this.subject.next({ kind: 'failed', reason: reason === 'unreachable' ? 'unreachable' : 'rejected' });
      }
    }
  }

  async capture(idea: Idea): Promise<CaptureOutcome> {
    try {
      const item = await firstValueFrom(this.gateway.create(idea));
      await this.refresh();
      return { kind: 'captured', item };
    } catch (error) {
      return { kind: 'failed', reason: backlogFailureOf(error) };
    }
  }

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

  /** Starts the drafting run of the item. Its card shows the run as launched while the runs API does not list it yet. */
  async draft(item: BacklogItem): Promise<DraftOutcome> {
    const spec: DraftSpec = {
      project: item.project ?? '',
      workflow: DRAFTING_WORKFLOW,
      inputs: { change: item.change ?? '', request: draftingRequestOf(item) },
    };
    try {
      const runId = await firstValueFrom(this.gateway.start(item.id, spec));
      this.launches.set(runId, this.clock.now());
      await this.refresh();
      return { kind: 'started', runId };
    } catch (error) {
      if (error instanceof GatewayRejectedError && error.code === 'run_not_started') {
        return { kind: 'not-started', refusal: error.refusal };
      }
      return { kind: 'failed', reason: backlogFailureOf(error) };
    }
  }

  private lastRun(item: BacklogItem): Promise<LastRun> {
    return readLastRun(this.runs, item, this.launches, this.clock.now());
  }
}

/** The last run of an item; a run the runs API does not list yet counts as launched during the grace period of `lastRunOf`. */
export async function readLastRun(runs: RunsGateway, item: BacklogItem, launches: ReadonlyMap<string, Date>, now: Date): Promise<LastRun> {
  const runId = item.runs.at(-1) ?? null;
  if (runId === null) {
    return lastRunOf(null, 'not-found', null, now);
  }
  let read: RunStatus | 'not-found';
  try {
    read = (await firstValueFrom(runs.get(runId))).status;
  } catch (error) {
    if (!(error instanceof RunNotFoundError)) {
      throw error;
    }
    read = 'not-found';
  }
  return lastRunOf(runId, read, launches.get(runId) ?? null, now);
}
