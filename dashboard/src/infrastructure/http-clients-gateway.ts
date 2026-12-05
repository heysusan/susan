import { from, type Observable } from 'rxjs';
import type { ClientsGateway } from '../application/clients';
import type { ClientPage, ClientQuery, ClientSummary } from '../domain/clients';
import { send } from './http-send';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toClient = (c: Schemas['ClientSummary']): ClientSummary => ({
  name: c.name,
  kind: c.kind ?? null,
  favorite: c.favorite,
  repositories: c.repositories,
  openCards: c.openCards,
  awaitingYou: c.awaitingYou,
  failedRuns24h: c.failedRuns24h,
  nextMilestone: c.nextMilestone === null ? null : { ...c.nextMilestone, dueOn: new Date(c.nextMilestone.dueOn) },
  lastActivity: c.lastActivity === null ? null : new Date(c.lastActivity),
});

/** Driven Adapter: reads the clients and marks the favorites through GET /clients and /clients/{owner}/favorite. */
export class HttpClientsGateway implements ClientsGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  list = (q: ClientQuery): Observable<ClientPage> => {
    const params = new URLSearchParams({ show: q.show, page: String(q.page) });
    if (q.q !== '') {
      params.set('q', q.q);
    }
    if (q.limit !== undefined) {
      params.set('limit', String(q.limit));
    }
    return from(
      send(this.fetcher, `${this.baseUrl}/clients?${params.toString()}`).then(async (r) => {
        const body = (await r.json()) as Schemas['ClientList'];
        return { clients: body.clients.map(toClient), total: body.total, page: body.page, limit: body.limit };
      }),
    );
  };

  favorite = (owner: string): Observable<void> => this.mark(owner, 'PUT');

  unfavorite = (owner: string): Observable<void> => this.mark(owner, 'DELETE');

  private mark(owner: string, method: 'PUT' | 'DELETE'): Observable<void> {
    return from(send(this.fetcher, `${this.baseUrl}/clients/${encodeURIComponent(owner)}/favorite`, { method }).then(() => undefined));
  }
}
