import { firstValueFrom } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { HttpBacklogGateway } from './http-backlog-gateway';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const item = (over: object = {}) => ({
  id: 'i1', type: 'Task', title: 'Export CSV des runs', description: 'Un bouton sur la liste.', priority: 'P2',
  change: 'export-csv-des-runs', creator: { kind: 'human', name: 'gregory' }, project: 'susan',
  status: 'backlog', blocked: false, runs: ['r1'], ...over,
});

type Call = { url: string; init: RequestInit };
const recording = (answer: () => Response) => {
  const calls: Call[] = [];
  const gateway = new HttpBacklogGateway('/api', async (url, init) => {
    calls.push({ url: String(url), init: init ?? {} });
    return answer();
  });
  return { calls, gateway };
};

describe('HttpBacklogGateway', () => {
  it('lists the items with a GET on /items and maps them to the domain', async () => {
    const { calls, gateway } = recording(() => json({ items: [item(), item({ id: 'i2', description: undefined, project: undefined, change: undefined, runs: [] })] }));
    const [full, bare] = await firstValueFrom(gateway.list());
    expect(calls[0]?.url).toBe('/api/items');
    expect(calls[0]?.init.method ?? 'GET').toBe('GET');
    expect(full).toEqual({
      id: 'i1', type: 'Task', title: 'Export CSV des runs', description: 'Un bouton sur la liste.', priority: 'P2',
      project: 'susan', change: 'export-csv-des-runs', status: 'backlog', blocked: false, runs: ['r1'], progress: null,
    });
    expect(bare).toMatchObject({ id: 'i2', description: '', project: null, change: null, runs: [] });
  });

  it('maps the progress of a change: known, unknown, and absent', async () => {
    const known = {
      known: true, reason: null, draftingBranch: true, accepted: 'branch', archived: 'none', tasks: { done: 5, total: 12 },
      draftingBranchUrl: 'https://forge/docs/propose-export-csv', changeBranch: 'feat/export-csv', changeBranchUrl: 'https://forge/feat/export-csv',
      review: null,
    };
    const unknown = {
      known: false, reason: 'forge-unavailable', draftingBranch: null, accepted: null, archived: null, tasks: null,
      draftingBranchUrl: null, changeBranch: null, changeBranchUrl: null, review: null,
    };
    const { gateway } = recording(() => json({ items: [item({ id: 'k', progress: known }), item({ id: 'u', progress: unknown }), item({ id: 'n' })] }));
    const [k, u, n] = await firstValueFrom(gateway.list());
    expect(k?.progress).toEqual({
      known: true, draftingBranch: true, accepted: 'branch', archived: 'none', tasks: { done: 5, total: 12 },
      draftingBranchUrl: 'https://forge/docs/propose-export-csv', changeBranch: 'feat/export-csv', changeBranchUrl: 'https://forge/feat/export-csv',
      review: null,
    });
    expect(u?.progress).toEqual({ known: false, reason: 'forge-unavailable' });
    expect(n?.progress).toBeNull();
  });

  it('maps the review counts of a change unchanged (review-record « Review counts of a change »)', async () => {
    const progress = {
      known: true, reason: null, draftingBranch: true, accepted: 'none', archived: 'none', tasks: null,
      draftingBranchUrl: 'https://forge/docs/propose-export-csv', changeBranch: null, changeBranchUrl: null,
      review: { blocking: 2, nonBlocking: 1, nitpick: 3, status: null },
    };
    const { gateway } = recording(() => json({ items: [item({ id: 'r', progress })] }));
    const [r] = await firstValueFrom(gateway.list());
    expect(r?.progress).toMatchObject({ known: true, review: { blocking: 2, nonBlocking: 1, nitpick: 3 } });
  });

  it('gives a project with a JSON PATCH on /items/{id}', async () => {
    const { calls, gateway } = recording(() => json(item({ id: 'i 1' })));
    const updated = await firstValueFrom(gateway.assignProject('i 1', 'susan'));
    expect(updated).toMatchObject({ id: 'i 1', project: 'susan' });
    expect(calls[0]?.url).toBe('/api/items/i%201');
    expect(calls[0]?.init.method).toBe('PATCH');
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({ project: 'susan' });
  });

  it('closes an item with a JSON POST on /items/{id}/closure, the reason left out when empty', async () => {
    const { calls, gateway } = recording(() => json(item()));
    await firstValueFrom(gateway.close('i1', 'doublon'));
    await firstValueFrom(gateway.close('i1', ''));
    expect(calls.map((c) => [c.url, c.init.method, JSON.parse(String(c.init.body))])).toEqual([
      ['/api/items/i1/closure', 'POST', { reason: 'doublon' }],
      ['/api/items/i1/closure', 'POST', {}],
    ]);
  });

  it('raises the Problem code of a refused edit', async () => {
    const { gateway } = recording(() => new Response(JSON.stringify({ code: 'project_already_set' }), { status: 409 }));
    await expect(firstValueFrom(gateway.assignProject('i1', 'susan'))).rejects.toMatchObject({ status: 409, code: 'project_already_set' });
  });

  it('captures an idea as a Task with a JSON POST on /items', async () => {
    const { calls, gateway } = recording(() => json(item({ runs: [] }), 201));
    const created = await firstValueFrom(
      gateway.create({ title: 'Export CSV des runs', description: 'Un bouton sur la liste.', project: 'susan', priority: 'P1', change: 'export-csv-des-runs' }),
    );
    expect(created).toMatchObject({ id: 'i1', status: 'backlog', change: 'export-csv-des-runs' });
    expect(calls[0]?.url).toBe('/api/items');
    expect(calls[0]?.init.method).toBe('POST');
    expect(new Headers(calls[0]?.init.headers).get('Content-Type')).toBe('application/json');
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({
      type: 'Task', title: 'Export CSV des runs', description: 'Un bouton sur la liste.', project: 'susan', priority: 'P1', change: 'export-csv-des-runs',
    });
  });

  it('confirms an idea with a POST on the confirmation of the encoded identifier', async () => {
    const { calls, gateway } = recording(() => json(item({ status: 'ready' })));
    const confirmed = await firstValueFrom(gateway.confirm('a/b'));
    expect(confirmed.status).toBe('ready');
    expect(calls[0]?.url).toBe('/api/items/a%2Fb/confirmation');
    expect(calls[0]?.init.method).toBe('POST');
  });

  it('starts the drafting run with a JSON POST on the runs of the item and returns the run identifier', async () => {
    const { calls, gateway } = recording(() => json({ run_id: 'r42' }, 201));
    const runId = await firstValueFrom(
      gateway.start('a/b', { project: 'susan', workflow: 'openspec-tdd/flow-propose', inputs: { change: 'export-csv-des-runs', request: 'Export CSV des runs' } }),
    );
    expect(runId).toBe('r42');
    expect(calls[0]?.url).toBe('/api/items/a%2Fb/runs');
    expect(calls[0]?.init.method).toBe('POST');
    expect(new Headers(calls[0]?.init.headers).get('Content-Type')).toBe('application/json');
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual({
      project: 'susan', workflow: 'openspec-tdd/flow-propose', inputs: { change: 'export-csv-des-runs', request: 'Export CSV des runs' },
    });
  });

  it('turns a 422 change_not_valid Problem into a rejection carrying that code', async () => {
    const { gateway } = recording(() => json({ type: 'about:blank', title: 'Change not valid', status: 422, code: 'change_not_valid' }, 422));
    await expect(firstValueFrom(gateway.confirm('i1'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 422, code: 'change_not_valid' });
  });

  it('keeps the refusal of the operator on a 502 run_not_started', async () => {
    const refusal = { title: 'Serveur arrêté', hint: 'Démarrez le serveur awf, puis relancez.' };
    const { gateway } = recording(() => json({ code: 'run_not_started', refusal }, 502));
    await expect(firstValueFrom(gateway.start('i1', { project: 'susan', workflow: 'w', inputs: {} }))).rejects.toMatchObject({
      constructor: GatewayRejectedError, status: 502, code: 'run_not_started', refusal,
    });
  });

  it('keeps the refusal of the dashboard on a 502 run_not_started whose repository cannot be read', async () => {
    const refusal = {
      title: 'Le tableau de bord ne peut pas lire la branche « main » du dépôt « heysusan/susan-dev »',
      hint: "Soit le compte de forge du tableau de bord n'a pas accès à ce dépôt, soit la branche n'existe pas. Donnez à ce compte l'accès en lecture au dépôt sur Forgejo, ou créez la branche, puis relancez l'action.",
    };
    const { gateway } = recording(() => json({ code: 'run_not_started', refusal: { code: 'repository_unreadable', ...refusal } }, 502));
    await expect(firstValueFrom(gateway.start('i1', { project: 'susan', workflow: 'w', inputs: {} }))).rejects.toMatchObject({
      constructor: GatewayRejectedError, status: 502, code: 'run_not_started', refusal: { code: 'repository_unreadable', ...refusal },
    });
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gateway = new HttpBacklogGateway('/api', async () => { throw cause; });
    await expect(firstValueFrom(gateway.list())).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
