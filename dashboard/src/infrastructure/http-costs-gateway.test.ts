import { firstValueFrom } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { Cost } from '../domain/costs';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-costs-gateway');
beforeEach(async () => {
  M = await import('./http-costs-gateway');
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const apiCost = {
  model_micros: 1_200_000,
  cluster: { status: 'priced', amount_micros: 40_000, ongoing: false },
  total_micros: 1_240_000,
  tokens: 182_000,
  unpriced_tokens: 400,
  estimated: false,
  models: [
    { model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 181_600, amount_micros: 1_200_000, estimated: false },
    { model: 'mystery-model', label: 'mystery-model', tokens: 400, amount_micros: null, estimated: false },
  ],
  runs: 2,
};

const domainCost: Cost = {
  models: [
    { model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 181_600, amountMicros: 1_200_000, estimated: false },
    { model: 'mystery-model', label: 'mystery-model', tokens: 400, amountMicros: null, estimated: false },
  ],
  modelMicros: 1_200_000,
  cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
  totalMicros: 1_240_000,
  tokens: 182_000,
  unpricedTokens: 400,
  estimated: false,
  runs: 2,
};

const apiRunCost = {
  ...apiCost,
  cluster: { ...apiCost.cluster, cpu_millicores: 500, memory_bytes: 536_870_912, seconds: 1_800 },
  runs: 1,
};

const recording = (body: unknown) => {
  const urls: string[] = [];
  const fetcher = async (url: RequestInfo | URL, init?: RequestInit) => {
    urls.push(`${init?.method ?? 'GET'} ${String(url)}`);
    return json(body);
  };
  return { urls, fetcher };
};

describe('HttpCostsGateway', () => {
  it('reads the cost of a run on /costs/runs/{id} and maps it to the domain', async () => {
    const { urls, fetcher } = recording(apiRunCost);
    const cost = await firstValueFrom(new M.HttpCostsGateway('/api', fetcher).run('r1'));
    expect(urls).toEqual(['GET /api/costs/runs/r1']);
    expect(cost.modelMicros).toBe(1_200_000);
    expect(cost.cluster).toEqual({ status: 'priced', amountMicros: 40_000, ongoing: false });
    expect(cost.totalMicros).toBe(1_240_000);
    expect(cost.runs).toBe(1);
  });

  it('reads the cost of an item on /costs/items/{id}, with a null amount for an unpriced model', async () => {
    const { urls, fetcher } = recording(apiCost);
    const cost = await firstValueFrom(new M.HttpCostsGateway('/api', fetcher).item('item-1'));
    expect(urls).toEqual(['GET /api/costs/items/item-1']);
    expect(cost).toEqual(domainCost);
    expect(cost.models[1]?.amountMicros).toBeNull();
  });

  it('reads the costs of a month on /costs/months/{month} and maps every cost in it', async () => {
    const { urls, fetcher } = recording({
      month: '2026-11',
      total: apiCost,
      projects: [{ project: 'susan', cost: apiCost }],
      models: apiCost.models,
      changes: [{ change: 'usage-costing', cost: apiCost }],
    });
    const month = await firstValueFrom(new M.HttpCostsGateway('/api', fetcher).month('2026-11'));
    expect(urls).toEqual(['GET /api/costs/months/2026-11']);
    expect(month).toEqual({
      month: '2026-11',
      total: domainCost,
      projects: [{ project: 'susan', cost: domainCost }],
      models: domainCost.models,
      changes: [{ change: 'usage-costing', cost: domainCost }],
    });
  });

  it('gives a rejected error with the code run_not_found for a 404 problem', async () => {
    const gateway = new M.HttpCostsGateway('/api', async () =>
      json({ title: 'Run not found', status: 404, code: 'run_not_found' }, 404),
    );
    await expect(firstValueFrom(gateway.run('nope'))).rejects.toMatchObject({
      constructor: GatewayRejectedError,
      status: 404,
      code: 'run_not_found',
    });
  });

  it('gives an unreachable error whose cause is the network failure', async () => {
    const cause = new TypeError('network');
    const gateway = new M.HttpCostsGateway('/api', async () => {
      throw cause;
    });
    await expect(firstValueFrom(gateway.month('2026-11'))).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });
});
