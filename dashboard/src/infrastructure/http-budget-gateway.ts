import { from, type Observable } from 'rxjs';
import type { BudgetGateway, CapsChange } from '../application/budget';
import type { BudgetEntry, BudgetReading, CapReading } from '../domain/budget';
import { send } from './http-send';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toCap = (c: Schemas['CapReading']): CapReading => ({ spent: c.spent, cap: c.cap, remaining: c.remaining, share: c.share, state: c.state });

const toReading = (r: Schemas['BudgetReading']): BudgetReading => ({
  project: r.project,
  monthEnd: r.month_end,
  tokens: toCap(r.tokens),
  euros: toCap(r.euros),
  cancelledRuns: r.cancelled_runs,
  history: r.history.map((c) => ({ at: c.at, author: c.author, kind: c.kind, old: c.old, new: c.new })),
});

// ponytail: an entry with neither reading nor error breaks the contract; it reads as an error without title so the gauge says nothing wrong.
const toEntry = (e: Schemas['BudgetEntry']): BudgetEntry =>
  e.reading !== undefined ? { project: e.project, reading: toReading(e.reading) } : { project: e.project, error: e.error ?? { code: '', title: '', hint: '' } };

/** Driven Adapter: reads and changes the monthly caps through the API described by api/openapi.yaml. */
export class HttpBudgetGateway implements BudgetGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  list = (): Observable<readonly BudgetEntry[]> =>
    from(send(this.fetcher, `${this.baseUrl}/budgets`).then(async (r) => ((await r.json()) as Schemas['BudgetList']).budgets.map(toEntry)));

  get = (project: string): Observable<BudgetReading> =>
    from(send(this.fetcher, this.url(project)).then(async (r) => toReading((await r.json()) as Schemas['BudgetReading'])));

  setCaps = (project: string, caps: CapsChange): Observable<BudgetReading> => {
    const body: Schemas['CapsUpdate'] = { tokens: caps.tokens, euros_micros: caps.eurosMicros };
    return from(
      send(this.fetcher, this.url(project), { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }).then(async (r) =>
        toReading((await r.json()) as Schemas['BudgetReading']),
      ),
    );
  };

  private url(project: string): string {
    return `${this.baseUrl}/projects/${encodeURIComponent(project)}/budget`;
  }
}
