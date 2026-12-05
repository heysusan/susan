import { from, type Observable } from 'rxjs';
import type { CostsGateway } from '../application/costs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { Cost, ModelLine, MonthCosts } from '../domain/costs';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toModelLine = (m: Schemas['ModelCost']): ModelLine => ({
  model: m.model,
  label: m.label,
  tokens: m.tokens,
  amountMicros: m.amount_micros,
  estimated: m.estimated,
});

const toCost = (c: Schemas['Cost'] | Schemas['RunCost']): Cost => ({
  models: c.models.map(toModelLine),
  modelMicros: c.model_micros,
  cluster: { status: c.cluster.status, amountMicros: c.cluster.amount_micros, ongoing: c.cluster.ongoing },
  totalMicros: c.total_micros,
  tokens: c.tokens,
  unpricedTokens: c.unpriced_tokens,
  estimated: c.estimated,
  runs: c.runs,
});

const toMonthCosts = (m: Schemas['MonthCosts']): MonthCosts => ({
  month: m.month,
  total: toCost(m.total),
  projects: m.projects.map((p) => ({ project: p.project, cost: toCost(p.cost) })),
  models: m.models.map(toModelLine),
  changes: m.changes.map((c) => ({ change: c.change, cost: toCost(c.cost) })),
});

/** Driven Adapter : lit les coûts par l'API décrite par api/openapi.yaml. */
export class HttpCostsGateway implements CostsGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  run = (id: string): Observable<Cost> => from(this.get<Schemas['RunCost']>(`/costs/runs/${encodeURIComponent(id)}`).then(toCost));

  item = (id: string): Observable<Cost> => from(this.get<Schemas['Cost']>(`/costs/items/${encodeURIComponent(id)}`).then(toCost));

  month = (month: string): Observable<MonthCosts> =>
    from(this.get<Schemas['MonthCosts']>(`/costs/months/${encodeURIComponent(month)}`).then(toMonthCosts));

  private async get<T>(path: string): Promise<T> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { method: 'GET', headers: { Accept: 'application/json, application/problem+json' } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      throw new GatewayRejectedError(response.status, await problemCode(response));
    }
    return (await response.json()) as T;
  }
}

async function problemCode(response: Response): Promise<string | null> {
  try {
    const body = (await response.json()) as Partial<Schemas['Problem']>;
    return typeof body.code === 'string' ? body.code : null;
  } catch {
    return null; // corps absent ou non JSON : le statut HTTP suffit
  }
}
