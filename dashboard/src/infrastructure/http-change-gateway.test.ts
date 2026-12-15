import { lastValueFrom } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { ReviewRecord } from '../domain/review';
import type { Waiver } from '../domain/waiver';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-change-gateway');
beforeEach(async () => {
  M = await import('./http-change-gateway');
});

/** Stands for the error that fetch throws when the network fails. */
class NetworkFailure extends Error {}

type Call = { url: string; init: RequestInit };
const json = (body: unknown, status = 200): Response =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const problem = (status: number, code: string, extra: Record<string, unknown> = {}): Response =>
  new Response(JSON.stringify({ type: 'about:blank', title: 'Refused', status, code, ...extra }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  });
const recording = (answer: () => Response) => {
  const calls: Call[] = [];
  const gateway = new M.HttpChangeGateway('/api', async (url, init) => {
    calls.push({ url: String(url), init: init ?? {} });
    return answer();
  });
  return { calls, gateway };
};

const ITEM = {
  id: 'it/1',
  type: 'task',
  title: 'Review page',
  priority: 'medium',
  creator: 'human',
  status: 'todo',
  blocked: false,
  stopped_for_budget: false,
  runs: [],
  requests: [],
};

const RECORD: ReviewRecord = {
  run: 'r42',
  commit: 'abc123',
  status: 'revise',
  counts: { blocking: 1, nonBlocking: 0, nitpick: 0 },
  findings: [
    { reviewer: 'egm-style', label: 'Blocker', scope: 'design.md', finding: 'Tense', recommendation: 'Use the present', rawSeverity: 'high', severity: 'blocking' },
    { reviewer: 'egm-design', label: 'Odd', scope: 'tasks.md', finding: 'Order', recommendation: 'Reorder', rawSeverity: 'weird', severity: null },
  ],
};

const WAIVER: Waiver = { gate: 'scope', reason: 'Docs only', author: 'Ada', granted: '2026-12-15', expires: '2026-12-22', valid: true };

describe('HttpChangeGateway', () => {
  it('reads the item on GET /items/{id} with the encoded identifier and gives its id, change, title and repository', async () => {
    const { calls, gateway } = recording(() => json({ ...ITEM, change: 'dashboard-review', repository: 'acme/shop' }));
    await expect(lastValueFrom(gateway.item('it/1'))).resolves.toEqual({ id: 'it/1', change: 'dashboard-review', title: 'Review page', repository: 'acme/shop' });
    expect(calls).toHaveLength(1);
    expect(calls[0]?.url).toBe('/api/items/it%2F1');
    expect(calls[0]?.init.method ?? 'GET').toBe('GET');
  });

  it('gives a null change for an item that the API gives without change', async () => {
    const { gateway } = recording(() => json(ITEM));
    await expect(lastValueFrom(gateway.item('it/1'))).resolves.toEqual({ id: 'it/1', change: null, title: 'Review page', repository: null });
  });

  it('reads the review on GET /items/{id}/review and keeps a finding with a null severity unclassified', async () => {
    const { calls, gateway } = recording(() => json(RECORD));
    const record = await lastValueFrom(gateway.review('it/1'));
    expect(calls[0]?.url).toBe('/api/items/it%2F1/review');
    expect(calls[0]?.init.method ?? 'GET').toBe('GET');
    expect(record).toEqual(RECORD);
    expect(record.findings[1]?.severity).toBeNull();
  });

  it('turns a 404 review_not_found Problem into a rejection carrying that code (No review)', async () => {
    const { gateway } = recording(() => problem(404, 'review_not_found'));
    await expect(lastValueFrom(gateway.review('it/1'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 404, code: 'review_not_found' });
  });

  it('turns a 422 review_unreadable Problem into a rejection carrying that code (Unreadable review)', async () => {
    const { gateway } = recording(() => problem(422, 'review_unreadable'));
    await expect(lastValueFrom(gateway.review('it/1'))).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 422, code: 'review_unreadable' });
  });

  it('lists the waivers on GET /items/{id}/waivers, newest first as the API gives them', async () => {
    const older: Waiver = { ...WAIVER, gate: 'tdd-red', granted: '2026-11-01', expires: '2026-11-05', valid: false };
    const { calls, gateway } = recording(() => json({ waivers: [WAIVER, older] }));
    await expect(lastValueFrom(gateway.waivers('it/1'))).resolves.toEqual([WAIVER, older]);
    expect(calls[0]?.url).toBe('/api/items/it%2F1/waivers');
    expect(calls[0]?.init.method ?? 'GET').toBe('GET');
  });

  it('grants a waiver with a POST of the form as JSON on /items/{id}/waivers and gives the recorded waiver (Waiver recorded)', async () => {
    const { calls, gateway } = recording(() => json(WAIVER, 201));
    const form = { gate: 'scope', reason: 'Docs only', author: 'Ada', days: 7 };
    await expect(lastValueFrom(gateway.grant('it/1', form))).resolves.toEqual(WAIVER);
    expect(calls[0]?.url).toBe('/api/items/it%2F1/waivers');
    expect(calls[0]?.init.method).toBe('POST');
    expect(JSON.parse(String(calls[0]?.init.body))).toEqual(form);
  });

  it('turns a 400 invalid_waiver Problem into a rejection carrying that code and the refused field (Duration refused)', async () => {
    const { gateway } = recording(() => problem(400, 'invalid_waiver', { field: 'days' }));
    await expect(lastValueFrom(gateway.grant('it/1', { gate: 'scope', reason: 'Docs only', author: 'Ada', days: 31 }))).rejects.toMatchObject({
      constructor: GatewayRejectedError,
      status: 400,
      code: 'invalid_waiver',
      field: 'days',
    });
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new NetworkFailure('network');
    const gateway = new M.HttpChangeGateway('/api', async () => {
      throw cause;
    });
    await expect(lastValueFrom(gateway.review('it/1'))).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
