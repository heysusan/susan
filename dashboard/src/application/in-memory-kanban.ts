import { defer, map, NEVER, of, take, throwError, type Observable } from 'rxjs';
import type { BacklogItem, Priority } from '../domain/backlog';
import { columnOf, COLUMNS } from '../domain/board';
import { lastRunOfCard, type ClientCount, type KanbanBoard, type KanbanCard, type KanbanFilter, type KanbanItem, type Milestone, type RunCause, type RunProgress } from '../domain/kanban';
import type { RunStatus } from '../domain/run';
import { GatewayRejectedError } from './errors';
import type { ItemPage, KanbanGateway, MilestoneList, OpenedPullRequest } from './kanban';

/**
 * Test double of `KanbanGateway`: builds the board the server would serve from a list of items and the status of their
 * runs, with the rules of internal/projects/application/board.go (column, order, filters, client counts, cut per column).
 */
export class InMemoryKanban implements KanbanGateway {
  readonly calls: { readonly filter: KanbanFilter; readonly perColumn: number | undefined }[] = [];
  /** The milestones of each repository; a repository absent answers 404 repository_not_found. */
  readonly milestoneLists = new Map<string, MilestoneList | Error>();
  readonly milestoneReads: string[] = [];
  /** Every change of priority or milestone, in order; `writeError` makes the next ones fail. */
  readonly writes: { readonly id: string; readonly priority?: string; readonly milestone?: number | null }[] = [];
  writeError: Error | null = null;
  /** When set, a change answers only when the test emits on it. */
  pendingWrite: Observable<unknown> | null = null;
  /** Every item whose pull request was asked for, in order; `pullRequestError` makes the next ones fail. */
  readonly pullRequestCalls: string[] = [];
  pullRequestError: Error | null = null;
  /** The pull request each opening answers. */
  pullRequest: OpenedPullRequest = { number: 7, url: 'https://forge.internal/acme/web/pulls/7' };
  /** The priority and milestone written per item, applied over the items read. */
  private readonly written = new Map<string, Partial<Pick<KanbanItem, 'priority' | 'milestone'>>>();
  private lastRead: readonly KanbanItem[] = [];

  constructor(
    private readonly read: () => Observable<readonly BacklogItem[]>,
    private readonly statusOf: (runId: string) => RunStatus | null,
    private readonly causeOf: (runId: string) => RunCause | null = () => null,
    private readonly progressOf: (runId: string) => RunProgress | null = () => null,
  ) {}

  board = (filter: KanbanFilter, perColumn?: number): Observable<KanbanBoard> => {
    this.calls.push({ filter, perColumn });
    return this.read().pipe(map((items) => this.boardOf(items, filter, perColumn ?? 20)));
  };

  items = (): Observable<ItemPage> => NEVER;

  milestones = (repository: string): Observable<MilestoneList> => {
    this.milestoneReads.push(repository);
    const list = this.milestoneLists.get(repository);
    if (list === undefined) return throwError(() => new GatewayRejectedError(404, 'repository_not_found'));
    return list instanceof Error ? throwError(() => list) : of(list);
  };

  openPullRequest = (itemId: string): Observable<OpenedPullRequest> => {
    this.pullRequestCalls.push(itemId);
    const error = this.pullRequestError;
    if (error !== null) return throwError(() => error);
    return this.pendingWrite === null ? of(this.pullRequest) : this.pendingWrite.pipe(take(1), map(() => this.pullRequest));
  };

  setPriority = (itemId: string, priority: Priority): Observable<KanbanItem> => this.write(itemId, { priority }, { priority });

  setMilestone = (itemId: string, milestone: number | null): Observable<KanbanItem> => {
    const known = this.lastRead.flatMap((i) => (i.milestone === null ? [] : [i.milestone])).find((m) => m.id === milestone);
    const listed = [...this.milestoneLists.values()].flatMap((l) => (l instanceof Error ? [] : l.milestones)).find((m) => m.id === milestone);
    const value: Milestone | null = milestone === null ? null : (listed ?? known ?? { id: milestone, title: '', dueOn: null, state: 'unknown', late: false });
    return this.write(itemId, { milestone }, { milestone: value });
  };

  private write(id: string, sent: { readonly priority?: string; readonly milestone?: number | null }, change: Partial<Pick<KanbanItem, 'priority' | 'milestone'>>): Observable<KanbanItem> {
    this.writes.push({ id, ...sent });
    const error = this.writeError;
    if (error !== null) return throwError(() => error);
    const apply = (): KanbanItem => {
      this.written.set(id, { ...this.written.get(id), ...change });
      return { ...(this.lastRead.find((i) => i.id === id) as KanbanItem), ...this.written.get(id) };
    };
    return this.pendingWrite === null ? defer(() => of(apply())) : this.pendingWrite.pipe(take(1), map(apply));
  }

  private boardOf(items: readonly BacklogItem[], filter: KanbanFilter, perColumn: number): KanbanBoard {
    const kanban = items
      .filter((i) => i.type === 'Task')
      .map((i): KanbanItem => ({ repository: null, client: null, milestone: null, buildBranch: null, ...i, ...this.written.get(i.id) }))
      .filter((i) => filter.priorities.length === 0 || filter.priorities.includes(i.priority))
      .filter((i) => filter.milestone === null || (filter.milestone === 'none' ? i.milestone === null : i.milestone?.id === filter.milestone));
    this.lastRead = kanban;
    const counts = new Map<string, number>();
    kanban.forEach((i) => i.client !== null && counts.set(i.client, (counts.get(i.client) ?? 0) + 1));
    const clients: ClientCount[] = [...counts].map(([client, cards]) => ({ client, cards })).sort((a, b) => b.cards - a.cards || a.client.localeCompare(b.client));
    const wanted = filter.clients.map((c) => c.toLowerCase());
    const cards = kanban
      .filter((i) => wanted.length === 0 || (i.client !== null && wanted.includes(i.client.toLowerCase())))
      .sort(
        (a, b) =>
          a.priority.localeCompare(b.priority) ||
          (a.milestone?.dueOn?.getTime() ?? Infinity) - (b.milestone?.dueOn?.getTime() ?? Infinity) ||
          a.title.localeCompare(b.title, 'fr') ||
          a.id.localeCompare(b.id),
      )
      .map((item): KanbanCard => {
        const runId = item.runs.at(-1);
        return { item, lastRun: runId === undefined ? null : { id: runId, status: this.statusOf(runId), cause: this.causeOf(runId), progress: this.progressOf(runId) } };
      });
    return {
      columns: COLUMNS.map((id) => {
        const inColumn = cards.filter((c) => columnOf(c.item, lastRunOfCard(c.lastRun)) === id);
        return { id, total: inColumn.length, cards: inColumn.slice(0, perColumn) };
      }),
      clients,
    };
  }
}
