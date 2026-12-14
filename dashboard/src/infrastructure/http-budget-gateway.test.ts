import { firstValueFrom } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { BudgetReading } from '../domain/budget';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./http-budget-gateway');
beforeEach(async () => {
  M = await import('./http-budget-gateway');
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

const apiReading = {
  project: 'acme',
  month_end: '2026-12-31T23:59:59Z',
  tokens: { spent: 1_200, cap: 1_000, remaining: -200, share: 120, state: 'exhausted' },
  euros: { spent: 10_000_000, cap: null, remaining: 0, share: 0, state: 'unset' },
  cancelled_runs: ['r1'],
  history: [{ at: '2026-12-01T09:00:00Z', author: 'local', kind: 'tokens', old: null, new: 1_000 }],
};

const reading: BudgetReading = {
  project: 'acme',
  monthEnd: '2026-12-31T23:59:59Z',
  tokens: { spent: 1_200, cap: 1_000, remaining: -200, share: 120, state: 'exhausted' },
  euros: { spent: 10_000_000, cap: null, remaining: 0, share: 0, state: 'unset' },
  cancelledRuns: ['r1'],
  history: [{ at: '2026-12-01T09:00:00Z', author: 'local', kind: 'tokens', old: null, new: 1_000 }],
};

const recording = (answer: Response) => {
  const calls: { call: string; body: string | null }[] = [];
  const fetcher = async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ call: `${init?.method ?? 'GET'} ${String(url)}`, body: typeof init?.body === 'string' ? init.body : null });
    return answer;
  };
  return { calls, fetcher };
};

describe('HttpBudgetGateway', () => {
  it('lists the budgets on /budgets, an entry with a reading and an entry with an error', async () => {
    const error = { code: 'budget_unreadable', title: 'La dépense ne peut pas être lue', hint: 'Réessayez dans une minute.' };
    const { calls, fetcher } = recording(json({ budgets: [{ project: 'acme', reading: apiReading }, { project: 'beta', error }] }));

    const entries = await firstValueFrom(new M.HttpBudgetGateway('/api', fetcher).list());

    expect(calls.map((c) => c.call)).toEqual(['GET /api/budgets']);
    expect(entries).toEqual([{ project: 'acme', reading }, { project: 'beta', error }]);
  });

  it('reads the budget of a project on /projects/{name}/budget', async () => {
    const { calls, fetcher } = recording(json(apiReading));

    expect(await firstValueFrom(new M.HttpBudgetGateway('/api', fetcher).get('a b'))).toEqual(reading);
    expect(calls.map((c) => c.call)).toEqual(['GET /api/projects/a%20b/budget']);
  });

  it('sends only tokens and euros_micros with PUT, a null cap included, and maps the reading answered', async () => {
    const { calls, fetcher } = recording(json(apiReading));

    const got = await firstValueFrom(new M.HttpBudgetGateway('/api', fetcher).setCaps('acme', { tokens: 1_000, eurosMicros: null }));

    expect(got).toEqual(reading);
    expect(calls.map((c) => c.call)).toEqual(['PUT /api/projects/acme/budget']);
    expect(JSON.parse(calls[0]!.body!)).toEqual({ tokens: 1_000, euros_micros: null });
  });

  it('fails with GatewayRejectedError carrying the code, the title and the hint of a refusal', async () => {
    const refusal = { code: 'budget_invalid', title: 'Plafond invalide', hint: 'Saisissez un plafond supérieur à zéro.' };
    const { fetcher } = recording(json({ code: 'budget_invalid', refusal }, 400));

    const error = await firstValueFrom(new M.HttpBudgetGateway('/api', fetcher).setCaps('acme', { tokens: 0, eurosMicros: null })).catch((e: unknown) => e);

    expect(error).toBeInstanceOf(GatewayRejectedError);
    expect((error as GatewayRejectedError).code).toBe('budget_invalid');
    expect((error as GatewayRejectedError).refusal).toEqual(refusal);
  });

  it('fails with GatewayUnreachableError when the server cannot be reached', async () => {
    const fetcher = async (): Promise<Response> => {
      throw new TypeError('network');
    };

    await expect(firstValueFrom(new M.HttpBudgetGateway('/api', fetcher).list())).rejects.toBeInstanceOf(GatewayUnreachableError);
  });
});
