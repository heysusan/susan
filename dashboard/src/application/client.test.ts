import { NEVER, type Observable, of, throwError } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { ClientPage, ClientQuery, ClientSummary } from '../domain/clients';
import type { KanbanBoard, KanbanFilter, Milestone } from '../domain/kanban';
import type { ForgeRepository } from '../domain/repositories';
import { ClientProfile, type ClientProfileView, type OwnerRepositories } from './client';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { MilestoneList } from './kanban';

const summary = (name: string, over: Partial<ClientSummary> = {}): ClientSummary => ({
  name, kind: 'organization', favorite: false, repositories: 2, openCards: 5, awaitingYou: 0, failedRuns24h: 0, nextMilestone: null, lastActivity: null, ...over,
});
const repo = (fullName: string): ForgeRepository => {
  const [owner = '', name = ''] = fullName.split('/');
  return { fullName, owner, name, private: false, archived: false, mirror: false, empty: false, project: null };
};
const milestone = (id: number, title: string, over: Partial<Milestone> = {}): Milestone => ({ id, title, dueOn: null, state: 'open', late: false, ...over });
const boardOf = (done: number, other: number): KanbanBoard => ({
  clients: [],
  columns: [{ id: 'idea', total: other, cards: [] }, { id: 'done', total: done, cards: [] }],
});

class Fakes {
  queries: ClientQuery[] = [];
  owners: string[] = [];
  filters: { filter: KanbanFilter; perColumn: number | undefined }[] = [];
  clients: readonly ClientSummary[] = [summary('Acme'), summary('acme-labs')];
  clientsError: Error | null = null;
  repositories: OwnerRepositories = { repositories: [repo('Acme/api'), repo('Acme/web')], state: 'fresh' };
  milestoneLists = new Map<string, MilestoneList | Error>([
    ['Acme/api', { milestones: [milestone(1, 'v2'), milestone(2, 'Vieux', { state: 'closed' })], state: 'fresh' }],
    ['Acme/web', { milestones: [milestone(3, 'v2')], state: 'fresh' }],
  ]);
  boards = new Map<number, KanbanBoard | Error>([[1, boardOf(1, 2)], [3, boardOf(1, 0)]]);

  readonly clientsGateway = {
    list: (q: ClientQuery): Observable<ClientPage> => {
      this.queries.push(q);
      return this.clientsError ? throwError(() => this.clientsError) : of({ clients: this.clients, total: this.clients.length, page: 1, limit: 100 });
    },
  };
  readonly repositoriesGateway = {
    ofOwner: (owner: string): Observable<OwnerRepositories> => {
      this.owners.push(owner);
      return of(this.repositories);
    },
  };
  readonly kanban = {
    milestones: (repository: string): Observable<MilestoneList> => {
      const l = this.milestoneLists.get(repository);
      return l === undefined ? NEVER : l instanceof Error ? throwError(() => l) : of(l);
    },
    board: (filter: KanbanFilter, perColumn?: number): Observable<KanbanBoard> => {
      this.filters.push({ filter, perColumn });
      const b = this.boards.get(filter.milestone as number);
      return b === undefined ? NEVER : b instanceof Error ? throwError(() => b) : of(b);
    },
  };
}

/** An error no gateway raises: a bug, which must reach the global handler. */
class ProgrammingBug extends Error {}

const profileOf = (f: Fakes): ClientProfile => new ClientProfile(f.clientsGateway, f.repositoriesGateway, f.kanban);
const latest = (p: ClientProfile): ClientProfileView => {
  let state: ClientProfileView | undefined;
  p.state$().subscribe((s) => (state = s)).unsubscribe();
  return state!;
};

describe('ClientProfile', () => {
  it('is loading before the first read', () => {
    expect(latest(profileOf(new Fakes()))).toEqual({ kind: 'loading' });
  });

  it('reads the client under its own name, its repositories, and its open milestones with their progress', async () => {
    const f = new Fakes();
    const p = profileOf(f);
    await p.load('acme');
    expect(f.queries).toEqual([{ q: 'acme', show: 'all', page: 1, limit: 100 }]);
    expect(f.owners).toEqual(['acme']);
    const view = latest(p);
    expect(view.kind).toBe('ready');
    if (view.kind !== 'ready') return;
    expect(view.value.name).toBe('Acme');
    expect(view.value.kind).toBe('organization');
    expect(view.value.repositories).toEqual(['Acme/api', 'Acme/web']);
    expect(view.value.openCards).toBe(5);
    expect(view.value.milestones).toEqual([{ title: 'v2', ids: [1, 3], repositories: ['Acme/api', 'Acme/web'], dueOn: null, late: false, progress: { done: 2, total: 4 } }]);
    expect(view.value.unreadMilestones).toEqual([]);
    expect(f.filters.map((r) => [r.filter.clients, r.filter.milestone, r.perColumn])).toEqual([[['Acme'], 1, 1], [['Acme'], 3, 1]]);
  });

  it('names the repositories whose milestones cannot be read, and leaves a progress unread as null', async () => {
    const f = new Fakes();
    f.milestoneLists.set('Acme/web', new GatewayUnreachableError());
    f.boards.set(1, new GatewayRejectedError(500, null));
    const p = profileOf(f);
    await p.load('acme');
    const view = latest(p);
    expect(view.kind).toBe('ready');
    if (view.kind !== 'ready') return;
    expect(view.value.unreadMilestones).toEqual(['Acme/web']);
    expect(view.value.milestones).toEqual([{ title: 'v2', ids: [1], repositories: ['Acme/api'], dueOn: null, late: false, progress: null }]);
  });

  it('reads the next pages of the search until it meets the client under its exact name', async () => {
    const f = new Fakes();
    const pages = [[summary('acme-1')], [summary('Acme', { openCards: 9 })]];
    const clients = {
      list: (q: ClientQuery): Observable<ClientPage> => {
        f.queries.push(q);
        return of({ clients: pages[q.page - 1] ?? [], total: 2, page: q.page, limit: 1 });
      },
    };
    const p = new ClientProfile(clients, f.repositoriesGateway, f.kanban);
    await p.load('acme');
    expect(f.queries.map((q) => q.page)).toEqual([1, 2]);
    const view = latest(p);
    expect(view.kind === 'ready' && view.value.openCards).toBe(9);
  });

  it('says the client is unknown when no client has its name and the forge was read', async () => {
    const f = new Fakes();
    f.clients = [summary('acme-labs')];
    f.repositories = { repositories: [], state: 'fresh' };
    const p = profileOf(f);
    await p.load('acme');
    expect(latest(p)).toEqual({ kind: 'unknown' });
  });

  it('does not call a client unknown while the forge list was never read', async () => {
    const f = new Fakes();
    f.clients = [];
    f.repositories = { repositories: [], state: 'unavailable' };
    const p = profileOf(f);
    await p.load('acme');
    expect(latest(p)).toEqual({ kind: 'unlisted' });
  });

  it('fails with the reason of the read of the client', async () => {
    const f = new Fakes();
    f.clientsError = new GatewayUnreachableError();
    const p = profileOf(f);
    await p.load('acme');
    expect(latest(p)).toEqual({ kind: 'failed', reason: 'unreachable' });
    f.clientsError = new GatewayRejectedError(500, null);
    await p.load('acme');
    expect(latest(p)).toEqual({ kind: 'failed', reason: 'rejected' });
  });

  it('lets a programming error go up', async () => {
    const f = new Fakes();
    f.clientsError = new ProgrammingBug();
    await expect(profileOf(f).load('acme')).rejects.toBeInstanceOf(ProgrammingBug);
  });
});
