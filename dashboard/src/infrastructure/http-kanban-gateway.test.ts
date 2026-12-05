import { firstValueFrom } from 'rxjs';
import { describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { NO_FILTER } from '../domain/kanban';
import { HttpKanbanGateway } from './http-kanban-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const apiItem = (over: Record<string, unknown> = {}) => ({
  id: 'i1',
  type: 'Task',
  title: 'Site',
  priority: 'P1',
  creator: { kind: 'human', name: 'gregory' },
  status: 'ready',
  blocked: false,
  runs: ['run-1'],
  project: 'acme/site',
  repository: 'acme/site',
  client: 'acme',
  milestone: { id: 3, title: 'Lancement', dueOn: '2026-12-15T00:00:00Z', state: 'open', late: false },
  ...over,
});

const recorder = (answer: () => Response) => {
  const calls: { url: string; init: RequestInit | undefined }[] = [];
  const fetcher = async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init });
    return answer();
  };
  return { calls, fetcher };
};

describe('HttpKanbanGateway', () => {
  it('reads the board with repeated filters and maps the cards', async () => {
    const { calls, fetcher } = recorder(() =>
      json({
        columns: [{ id: 'ready', total: 5, cards: [{ item: apiItem(), lastRun: { id: 'run-1', status: null } }] }],
        clients: [{ client: 'acme', cards: 5 }],
      }),
    );
    const board = await firstValueFrom(
      new HttpKanbanGateway('/api', fetcher).board({ ...NO_FILTER, clients: ['acme', 'gregory'], priorities: ['P0'], milestone: 'none' }, 10),
    );
    expect(calls[0]!.url).toBe('/api/board?client=acme&client=gregory&priority=P0&milestone=none&perColumn=10');
    expect(board.clients).toEqual([{ client: 'acme', cards: 5 }]);
    const card = board.columns[0]!.cards[0]!;
    expect(board.columns[0]!.total).toBe(5);
    expect(card.lastRun).toEqual({ id: 'run-1', status: null, cause: null, progress: null });
    expect(card.item).toMatchObject({ id: 'i1', client: 'acme', repository: 'acme/site', project: 'acme/site', description: '', progress: null });
    expect(card.item.milestone).toEqual({ id: 3, title: 'Lancement', dueOn: new Date('2026-12-15T00:00:00Z'), state: 'open', late: false });
  });

  it('reads the cause of a failed last run, and none when the server gives none', async () => {
    const cause = { step: 'apply', reason: null, summary: 'ValueError: no tasks' };
    const { fetcher } = recorder(() =>
      json({
        columns: [{ id: 'ready', total: 2, cards: [
          { item: apiItem(), lastRun: { id: 'run-1', status: 'failed', cause } },
          { item: apiItem({ id: 'i2' }), lastRun: { id: 'run-2', status: 'failed' } },
        ] }],
        clients: [],
      }),
    );
    const board = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).board(NO_FILTER));
    expect(board.columns[0]!.cards.map((c) => c.lastRun)).toEqual([
      { id: 'run-1', status: 'failed', cause, progress: null },
      { id: 'run-2', status: 'failed', cause: null, progress: null },
    ]);
  });

  it('reads the progress of an active last run, its step and total null when the server gives none', async () => {
    const { fetcher } = recorder(() =>
      json({
        columns: [{ id: 'in-progress', total: 2, cards: [
          { item: apiItem(), lastRun: { id: 'run-1', status: 'running', workflow: 'openspec-tdd/flow-apply', currentStep: 'test', stepsDone: 2, stepsTotal: 6, startedAt: '2026-12-01T09:00:00Z' } },
          { item: apiItem({ id: 'i2' }), lastRun: { id: 'run-2', status: 'pending', workflow: 'openspec-tdd/flow-apply', stepsDone: 0, startedAt: '2026-12-01T09:00:00Z' } },
        ] }],
        clients: [],
      }),
    );
    const board = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).board(NO_FILTER));
    expect(board.columns[0]!.cards.map((c) => c.lastRun?.progress)).toEqual([
      { workflow: 'openspec-tdd/flow-apply', currentStep: 'test', stepsDone: 2, stepsTotal: 6, startedAt: new Date('2026-12-01T09:00:00Z') },
      { workflow: 'openspec-tdd/flow-apply', currentStep: null, stepsDone: 0, stepsTotal: null, startedAt: new Date('2026-12-01T09:00:00Z') },
    ]);
  });

  it('reads an item without client, repository nor milestone as null', async () => {
    const { fetcher } = recorder(() => json({ items: [apiItem({ client: undefined, repository: undefined, milestone: undefined })] }));
    const page = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).items(NO_FILTER, { limit: 50, cursor: null }));
    expect(page.items[0]).toMatchObject({ client: null, repository: null, milestone: null, buildBranch: null });
    expect(page.nextCursor).toBeNull();
  });

  it('reads the build branch of an item and its open pull request', async () => {
    const buildBranch = { name: 'test/smoke', defaultBranch: 'main', ahead: 2, pullRequest: 12 };
    const { fetcher } = recorder(() => json({ items: [apiItem({ buildBranch })] }));
    const page = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).items(NO_FILTER, { limit: 50, cursor: null }));
    expect(page.items[0]!.buildBranch).toEqual(buildBranch);
  });

  it('pages the items with a limit and the cursor of the previous page', async () => {
    const { calls, fetcher } = recorder(() => json({ items: [], nextCursor: 'abc' }));
    const page = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).items({ ...NO_FILTER, repositories: ['acme/site'] }, { limit: 2, cursor: 'xyz' }));
    expect(calls[0]!.url).toBe('/api/items?repository=acme%2Fsite&limit=2&cursor=xyz');
    expect(page.nextCursor).toBe('abc');
  });

  it('reads the milestones of a repository', async () => {
    const { calls, fetcher } = recorder(() =>
      json({ milestones: [{ id: 1, title: 'Sans date', dueOn: null, state: 'closed', late: false }], state: 'stale', refreshedAt: null }),
    );
    const list = await firstValueFrom(new HttpKanbanGateway('/api', fetcher).milestones('acme/site web'));
    expect(calls[0]!.url).toBe('/api/repositories/acme/site%20web/milestones');
    expect(list).toEqual({ milestones: [{ id: 1, title: 'Sans date', dueOn: null, state: 'closed', late: false }], state: 'stale' });
  });

  it('patches the priority, then the milestone, and detaches it with 0', async () => {
    const { calls, fetcher } = recorder(() => json(apiItem()));
    const gateway = new HttpKanbanGateway('/api', fetcher);
    await firstValueFrom(gateway.setPriority('i 1', 'P0'));
    await firstValueFrom(gateway.setMilestone('i1', 3));
    await firstValueFrom(gateway.setMilestone('i1', null));
    expect(calls.map((c) => [c.url, c.init?.method, c.init?.body])).toEqual([
      ['/api/items/i%201', 'PATCH', '{"priority":"P0"}'],
      ['/api/items/i1', 'PATCH', '{"milestone":3}'],
      ['/api/items/i1', 'PATCH', '{"milestone":0}'],
    ]);
  });

  it('opens the pull request of an item and gives its number and address, the refusal of the operator when refused', async () => {
    const { calls, fetcher } = recorder(() => json({ number: 7, url: 'https://forge.example/acme/site/pulls/7', created: true }, 201));
    expect(await firstValueFrom(new HttpKanbanGateway('/api', fetcher).openPullRequest('i 1'))).toEqual({ number: 7, url: 'https://forge.example/acme/site/pulls/7' });
    expect([calls[0]!.url, calls[0]!.init?.method]).toEqual(['/api/items/i%201/pull-request', 'POST']);

    const refusal = { code: 'nothing_to_merge', title: 'Rien à fusionner', hint: 'Rechargez la page.' };
    const refused = recorder(() => json({ type: 'x', title: 'x', status: 502, code: 'pull_request_refused', refusal }, 502));
    await expect(firstValueFrom(new HttpKanbanGateway('/api', refused.fetcher).openPullRequest('i1'))).rejects.toSatisfy(
      (e: unknown) => e instanceof GatewayRejectedError && e.code === 'pull_request_refused' && e.refusal?.code === 'nothing_to_merge',
    );
  });

  it('maps a refusal to a rejected error with the code of the Problem', async () => {
    const { fetcher } = recorder(() => json({ type: 'x', title: 'x', status: 422, code: 'milestone_unknown' }, 422));
    await expect(firstValueFrom(new HttpKanbanGateway('/api', fetcher).setMilestone('i1', 9))).rejects.toSatisfy(
      (e: unknown) => e instanceof GatewayRejectedError && e.status === 422 && e.code === 'milestone_unknown',
    );
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gateway = new HttpKanbanGateway('/api', async () => {
      throw cause;
    });
    await expect(firstValueFrom(gateway.board(NO_FILTER))).rejects.toSatisfy((e: unknown) => e instanceof GatewayUnreachableError && e.cause === cause);
  });
});
