import { of, throwError, type Observable } from 'rxjs';
import type { Server } from '../domain/server';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import { type ServersGateway, ServersBoard } from './servers';

const at = new Date('2026-10-27T09:00:00Z');
const server = (id: string, name: string, url = `http://${name}:2511`): Server => ({
  id, name, url, registeredAt: at, reachability: { state: 'reachable', checkedAt: at },
});

class FakeGateway implements ServersGateway {
  servers: Server[] = [server('1', 'park'), server('2', 'shop')];
  listError: Error | null = null;
  registerError: Error | null = null;
  removeError: Error | null = null;
  listCalls = 0;
  list = (): Observable<readonly Server[]> => {
    this.listCalls++;
    return this.listError === null ? of([...this.servers]) : throwError(() => this.listError);
  };
  register = (name: string, url: string): Observable<Server> => {
    if (this.registerError !== null) {
      return throwError(() => this.registerError);
    }
    const created: Server = { ...server(`n${this.servers.length + 1}`, name, url), reachability: { state: 'unknown', checkedAt: at } };
    this.servers.push(created);
    return of(created);
  };
  remove = (id: string): Observable<void> => {
    if (this.removeError !== null) {
      return throwError(() => this.removeError);
    }
    this.servers = this.servers.filter((s) => s.id !== id);
    return of(undefined);
  };
}

const names = (board: ServersBoard): string[] => {
  const { list } = board.current;
  return list.kind === 'ready' ? list.value.map((s) => s.name) : [];
};

describe('ServersBoard.refresh', () => {
  it('goes from loading to the list, and says it is checking while it reads', async () => {
    const board = new ServersBoard(new FakeGateway());
    const seen: string[] = [];
    board.state$().subscribe((s) => seen.push(`${s.list.kind}${s.checking ? '+checking' : ''}`));
    await board.refresh();
    expect(seen).toEqual(['loading', 'loading+checking', 'ready']);
    expect(names(board)).toEqual(['park', 'shop']);
  });

  it('keeps the list on screen while it is read again', async () => {
    const board = new ServersBoard(new FakeGateway());
    await board.refresh();
    const seen: string[] = [];
    board.state$().subscribe((s) => seen.push(`${s.list.kind}${s.checking ? '+checking' : ''}`));
    await board.refresh();
    expect(seen).toEqual(['ready', 'ready+checking', 'ready']);
  });

  it('turns the failures it knows into a reason, and lets a bug through', async () => {
    const gateway = new FakeGateway();
    const board = new ServersBoard(gateway);
    gateway.listError = new GatewayUnreachableError();
    await board.refresh();
    expect(board.current.list).toEqual({ kind: 'failed', reason: 'unreachable' });
    gateway.listError = new GatewayRejectedError(500, 'internal_error');
    await board.refresh();
    expect(board.current.list).toEqual({ kind: 'failed', reason: 'rejected' });
    gateway.listError = new RangeError('bug');
    await expect(board.refresh()).rejects.toBeInstanceOf(RangeError);
  });
});

describe('ServersBoard.register', () => {
  it('adds the server to the list at once and reads the list again to check it', async () => {
    const gateway = new FakeGateway();
    const board = new ServersBoard(gateway);
    await board.refresh();
    const outcome = await board.register('blog', 'http://blog:2511');
    expect(outcome).toMatchObject({ kind: 'registered', server: { name: 'blog' } });
    expect(names(board)).toContain('blog');
    expect(gateway.listCalls).toBeGreaterThanOrEqual(1);
    await vi.waitFor(() => expect(gateway.listCalls).toBe(2));
  });

  it.each([
    ['invalid_server_name', 'name', 'invalid'],
    ['server_name_taken', 'name', 'taken'],
    ['invalid_server_url', 'url', 'invalid'],
    ['server_url_taken', 'url', 'taken'],
  ] as const)('reports %s as a refusal of the %s field', async (code, field, problem) => {
    const gateway = new FakeGateway();
    gateway.registerError = new GatewayRejectedError(code.startsWith('server_') ? 409 : 400, code);
    const board = new ServersBoard(gateway);
    await board.refresh();
    expect(await board.register('x', 'http://x')).toEqual({ kind: 'refused', field, problem });
    expect(names(board)).toEqual(['park', 'shop']);
  });

  it('reports an unreachable dashboard, or an unknown rejection, as a failure', async () => {
    const gateway = new FakeGateway();
    const board = new ServersBoard(gateway);
    gateway.registerError = new GatewayUnreachableError();
    expect(await board.register('x', 'http://x')).toEqual({ kind: 'failed', reason: 'unreachable' });
    gateway.registerError = new GatewayRejectedError(500, 'internal_error');
    expect(await board.register('x', 'http://x')).toEqual({ kind: 'failed', reason: 'rejected' });
  });
});

describe('ServersBoard.remove', () => {
  it('takes the server out at once and returns it, so the removal can be undone', async () => {
    const board = new ServersBoard(new FakeGateway());
    await board.refresh();
    const outcome = await board.remove('1');
    expect(outcome).toMatchObject({ kind: 'removed', server: { name: 'park', url: 'http://park:2511' } });
    expect(names(board)).toEqual(['shop']);
  });

  it('puts the server back in its place when the removal fails', async () => {
    const gateway = new FakeGateway();
    const board = new ServersBoard(gateway);
    await board.refresh();
    gateway.removeError = new GatewayUnreachableError();
    expect(await board.remove('1')).toEqual({ kind: 'failed', reason: 'unreachable' });
    expect(names(board)).toEqual(['park', 'shop']);
  });

  it('counts a server that is already gone as removed', async () => {
    const gateway = new FakeGateway();
    const board = new ServersBoard(gateway);
    await board.refresh();
    gateway.removeError = new GatewayRejectedError(404, 'server_not_found');
    expect(await board.remove('1')).toMatchObject({ kind: 'removed' });
    expect(names(board)).toEqual(['shop']);
  });

  it('does nothing for an unknown server or while the list is not loaded', async () => {
    const board = new ServersBoard(new FakeGateway());
    expect(await board.remove('1')).toBeNull();
    await board.refresh();
    expect(await board.remove('nope')).toBeNull();
  });
});
