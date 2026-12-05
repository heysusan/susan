import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import type { Cost, MonthCosts } from '../domain/costs';
import type { CostsGateway } from './costs';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { Clock } from './ports';
import type { View } from './usecases';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./costs');
beforeEach(async () => {
  M = await import('./costs');
});

const cost: Cost = {
  models: [{ model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 182_000, amountMicros: 1_200_000, estimated: false }],
  modelMicros: 1_200_000,
  cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
  totalMicros: 1_240_000,
  tokens: 182_000,
  unpricedTokens: 0,
  estimated: false,
  runs: 1,
};

const monthCosts = (month: string): MonthCosts => ({
  month,
  total: cost,
  projects: [{ project: 'susan', cost }],
  models: cost.models,
  changes: [{ change: 'usage-costing', cost }],
});

class InMemoryCostsGateway implements CostsGateway {
  readonly askedMonths: string[] = [];
  monthError: Error | null = null;
  readonly runs = new Map<string, Cost>([['run-1', cost]]);
  run = (id: string): Observable<Cost> => {
    const found = this.runs.get(id);
    return found === undefined ? throwError(() => new GatewayRejectedError(404, 'run_not_found')) : of(found);
  };
  item = (id: string): Observable<Cost> =>
    id === 'item-1' ? of(cost) : throwError(() => new GatewayRejectedError(404, 'item_not_found'));
  month = (month: string): Observable<MonthCosts> => {
    this.askedMonths.push(month);
    return this.monthError === null ? of(monthCosts(month)) : throwError(() => this.monthError);
  };
}

class FakeClock implements Clock {
  // 23:30 at UTC-2 is already 01:30 on the 1st of December in UTC.
  at = new Date('2026-11-30T23:30:00-02:00');
  now = (): Date => this.at;
}

const lastView = (report: InstanceType<typeof M.CostsReport>): View<MonthCosts> | undefined => {
  let seen: View<MonthCosts> | undefined;
  report.state$().subscribe((v) => (seen = v)).unsubscribe();
  return seen;
};

describe('CostsReport.load', () => {
  it('asks the gateway for the current UTC month of the clock', async () => {
    const gateway = new InMemoryCostsGateway();
    const report = new M.CostsReport(gateway, new FakeClock());
    await report.load();
    expect(gateway.askedMonths).toEqual(['2026-12']);
    expect(lastView(report)).toEqual({ kind: 'ready', value: monthCosts('2026-12') });
  });

  it('keeps the month shown and exposes the failure when a read fails after a success', async () => {
    const gateway = new InMemoryCostsGateway();
    const report = new M.CostsReport(gateway, new FakeClock());
    await report.load();
    expect(report.failure).toBeNull();
    gateway.monthError = new GatewayUnreachableError();
    await report.load();
    expect(lastView(report)).toEqual({ kind: 'ready', value: monthCosts('2026-12') });
    expect(report.failure).toBe('unreachable');
  });
});

describe('readCost', () => {
  it('gives not-found for an unknown run', async () => {
    expect(await M.readCost(new InMemoryCostsGateway(), { run: 'nope' })).toEqual({ kind: 'failed', reason: 'not-found' });
  });
});
