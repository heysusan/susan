import { from, type Observable } from 'rxjs';
import type { ItemPage, KanbanGateway, MilestoneList, OpenedPullRequest } from '../application/kanban';
import type { Priority } from '../domain/backlog';
import { filterParams, type KanbanBoard, type KanbanFilter, type KanbanItem, type Milestone, type RunProgress } from '../domain/kanban';
import { toItem } from './http-backlog-gateway';
import { send } from './http-send';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toMilestone = (m: Schemas['Milestone']): Milestone => ({
  id: m.id,
  title: m.title,
  dueOn: m.dueOn === null ? null : new Date(m.dueOn),
  state: m.state,
  late: m.late,
});

const toKanbanItem = (i: Schemas['Item']): KanbanItem => ({
  ...toItem(i),
  repository: i.repository ?? null,
  client: i.client ?? null,
  milestone: i.milestone === undefined ? null : toMilestone(i.milestone),
  buildBranch: i.buildBranch ?? null,
});

const toProgress = (r: Schemas['BoardRun']): RunProgress | null =>
  r.workflow === undefined || r.startedAt === undefined
    ? null
    : { workflow: r.workflow, currentStep: r.currentStep ?? null, stepsDone: r.stepsDone ?? 0, stepsTotal: r.stepsTotal ?? null, startedAt: new Date(r.startedAt) };

const toBoard = (b: Schemas['Board']): KanbanBoard => ({
  columns: b.columns.map((c) => ({
    id: c.id,
    total: c.total,
    cards: c.cards.map((card) => ({
      item: toKanbanItem(card.item),
      lastRun: card.lastRun === null ? null : { id: card.lastRun.id, status: card.lastRun.status, cause: card.lastRun.cause ?? null, progress: toProgress(card.lastRun) },
    })),
  })),
  clients: b.clients.map((c) => ({ client: c.client, cards: c.cards })),
});

const query = (pairs: readonly (readonly [string, string])[]): string => {
  const q = new URLSearchParams(pairs.map(([k, v]) => [k, v]));
  return q.size === 0 ? '' : `?${q.toString()}`;
};

const JSON_BODY = { 'Content-Type': 'application/json' };

/** Driven Adapter: reads the board, the items and the milestones, and changes a card, through api/openapi.yaml. */
export class HttpKanbanGateway implements KanbanGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  board = (filter: KanbanFilter, perColumn?: number): Observable<KanbanBoard> =>
    from(
      this.json<Schemas['Board']>(`/board${query([...filterParams(filter), ...(perColumn === undefined ? [] : [['perColumn', String(perColumn)] as const])])}`).then(
        toBoard,
      ),
    );

  items = (filter: KanbanFilter, page: { readonly limit: number; readonly cursor: string | null }): Observable<ItemPage> =>
    from(
      this.json<Schemas['ItemList']>(
        `/items${query([...filterParams(filter), ['limit', String(page.limit)], ...(page.cursor === null ? [] : [['cursor', page.cursor] as const])])}`,
      ).then((l) => ({ items: l.items.map(toKanbanItem), nextCursor: l.nextCursor ?? null })),
    );

  milestones = (repository: string): Observable<MilestoneList> => {
    const slash = repository.indexOf('/');
    const path = `${encodeURIComponent(repository.slice(0, slash))}/${encodeURIComponent(repository.slice(slash + 1))}`;
    return from(
      this.json<Schemas['MilestoneList']>(`/repositories/${path}/milestones`).then((l) => ({ milestones: l.milestones.map(toMilestone), state: l.state })),
    );
  };

  setPriority = (itemId: string, priority: Priority): Observable<KanbanItem> => this.patch(itemId, { priority });

  setMilestone = (itemId: string, milestone: number | null): Observable<KanbanItem> => this.patch(itemId, { milestone: milestone ?? 0 });

  openPullRequest = (itemId: string): Observable<OpenedPullRequest> =>
    from(
      this.json<Schemas['OpenedPullRequest']>(`/items/${encodeURIComponent(itemId)}/pull-request`, { method: 'POST' }).then((p) => ({ number: p.number, url: p.url })),
    );

  private patch(itemId: string, body: Schemas['ItemUpdate']): Observable<KanbanItem> {
    return from(
      this.json<Schemas['Item']>(`/items/${encodeURIComponent(itemId)}`, { method: 'PATCH', headers: JSON_BODY, body: JSON.stringify(body) }).then(toKanbanItem),
    );
  }

  private async json<T>(path: string, init: RequestInit = {}): Promise<T> {
    const response = await send(this.fetcher, this.baseUrl + path, init);
    return (await response.json()) as T;
  }
}
