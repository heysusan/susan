import { NEVER, type Observable, of, Subject, throwError } from 'rxjs';
import { describe, expect, it } from 'vitest';
import type { ClientPage, ClientQuery, ClientSummary } from '../domain/clients';
import { ClientDirectory, type ClientsGateway, type ClientsState } from './clients';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';

const now = new Date('2026-11-30T12:00:00Z');
const clock = { now: () => now };

const client = (name: string, over: Partial<ClientSummary> = {}): ClientSummary => ({
  name, kind: 'user', favorite: false, repositories: 1, openCards: 1, awaitingYou: 0, failedRuns24h: 0, nextMilestone: null, lastActivity: null, ...over,
});

class FakeGateway implements ClientsGateway {
  readonly queries: ClientQuery[] = [];
  readonly marks: string[] = [];
  pages: (q: ClientQuery) => Observable<ClientPage> = (q) => of({ clients: [client('acme')], total: 1, page: q.page, limit: q.limit ?? 10 });
  markResult: Observable<void> = of(undefined);
  list = (q: ClientQuery): Observable<ClientPage> => {
    this.queries.push(q);
    return this.pages(q);
  };
  favorite = (owner: string): Observable<void> => {
    this.marks.push(`+${owner}`);
    return this.markResult;
  };
  unfavorite = (owner: string): Observable<void> => {
    this.marks.push(`-${owner}`);
    return this.markResult;
  };
}

const latest = (directory: ClientDirectory): ClientsState => {
  let state: ClientsState | undefined;
  directory.state$().subscribe((s) => (state = s)).unsubscribe();
  return state!;
};

describe('ClientDirectory', () => {
  it('reads a page of the clients for the query', async () => {
    const gateway = new FakeGateway();
    const directory = new ClientDirectory(gateway, clock);
    await directory.load({ q: 'ac', show: 'all', page: 2 });
    expect(gateway.queries).toEqual([{ q: 'ac', show: 'all', page: 2 }]);
    expect(latest(directory).list).toMatchObject({ kind: 'ready', value: { total: 1 } });
  });

  it('keeps the answer of the last query when an earlier one answers later', async () => {
    const gateway = new FakeGateway();
    const slow = new Subject<ClientPage>();
    gateway.pages = (q) => (q.q === 'slow' ? slow : of({ clients: [client('fast')], total: 1, page: 1, limit: 10 }));
    const directory = new ClientDirectory(gateway, clock);
    const first = directory.load({ q: 'slow', show: 'all', page: 1 });
    await directory.load({ q: 'fast', show: 'all', page: 1 });
    slow.next({ clients: [client('slow')], total: 1, page: 1, limit: 10 });
    slow.complete();
    await first;
    const list = latest(directory).list;
    expect(list.kind === 'ready' && list.value.clients.map((c) => c.name)).toEqual(['fast']);
  });

  it('says why the page could not be read', async () => {
    const gateway = new FakeGateway();
    gateway.pages = () => throwError(() => new GatewayUnreachableError());
    const directory = new ClientDirectory(gateway, clock);
    await directory.load({ q: '', show: 'active', page: 1 });
    expect(latest(directory).list).toEqual({ kind: 'failed', reason: 'unreachable' });
  });

  it('lets a programming error through', async () => {
    const gateway = new FakeGateway();
    gateway.pages = () => throwError(() => new TypeError('bug'));
    await expect(new ClientDirectory(gateway, clock).load({ q: '', show: 'active', page: 1 })).rejects.toBeInstanceOf(TypeError);
  });

  it('walks every page of all the clients, 100 at a time, for the overview', async () => {
    const gateway = new FakeGateway();
    const everyone = Array.from({ length: 150 }, (_, i) => client(`c${i}`, { repositories: 2 }));
    gateway.pages = (q) => of({ clients: everyone.slice((q.page - 1) * 100, q.page * 100), total: 150, page: q.page, limit: 100 });
    const directory = new ClientDirectory(gateway, clock);
    await directory.loadOverview();
    expect(gateway.queries).toEqual([
      { q: '', show: 'all', page: 1, limit: 100 },
      { q: '', show: 'all', page: 2, limit: 100 },
    ]);
    expect(latest(directory).overview).toMatchObject({ kind: 'ready', value: { clients: 150, repositories: 300 } });
  });

  it('marks a favorite at once, and puts it back when the server fails', async () => {
    const gateway = new FakeGateway();
    const directory = new ClientDirectory(gateway, clock);
    await directory.load({ q: '', show: 'all', page: 1 });
    const pending = new Subject<void>();
    gateway.markResult = pending;
    const outcome = directory.toggleFavorite('acme');
    const marked = latest(directory).list;
    expect(marked.kind === 'ready' && marked.value.clients[0]!.favorite).toBe(true);
    pending.error(new GatewayRejectedError(500, null));
    expect(await outcome).toEqual({ kind: 'failed', reason: 'rejected', favorite: true });
    const back = latest(directory).list;
    expect(back.kind === 'ready' && back.value.clients[0]!.favorite).toBe(false);
    expect(gateway.marks).toEqual(['+acme']);
  });

  it('removes a favorite with DELETE', async () => {
    const gateway = new FakeGateway();
    gateway.pages = () => of({ clients: [client('acme', { favorite: true })], total: 1, page: 1, limit: 10 });
    const directory = new ClientDirectory(gateway, clock);
    await directory.load({ q: '', show: 'favorites', page: 1 });
    expect(await directory.toggleFavorite('acme')).toEqual({ kind: 'done', favorite: false });
    expect(gateway.marks).toEqual(['-acme']);
  });

  it('starts loading', () => {
    const gateway = new FakeGateway();
    gateway.pages = () => NEVER;
    expect(latest(new ClientDirectory(gateway, clock))).toEqual({ list: { kind: 'loading' }, overview: { kind: 'loading' } });
  });
});
