import { from, type Observable } from 'rxjs';
import type { ChangeGateway } from '../application/change';
import type { ReviewRecord } from '../domain/review';
import type { Waiver, WaiverForm } from '../domain/waiver';
import { send } from './http-send';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

/** The item as the change page needs it: its identifier, the change it carries, its title and its repository on the cluster forge. */
export interface ChangeItem {
  readonly id: string;
  readonly change: string | null;
  readonly title: string;
  /** "owner/name"; null for an item without repository on the cluster forge. */
  readonly repository: string | null;
}

/** Driven Adapter: GET /items/{id}, GET /items/{id}/review, GET and POST /items/{id}/waivers. */
export class HttpChangeGateway implements ChangeGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  private readonly url = (itemId: string, path = ''): string => `${this.baseUrl}/items/${encodeURIComponent(itemId)}${path}`;

  item = (itemId: string): Observable<ChangeItem> =>
    from(
      send(this.fetcher, this.url(itemId)).then(async (r) => {
        const b = (await r.json()) as Schemas['ItemDetail'];
        return { id: b.id, change: b.change ?? null, title: b.title, repository: b.repository ?? null };
      }),
    );

  review = (itemId: string): Observable<ReviewRecord> =>
    from(send(this.fetcher, this.url(itemId, '/review')).then(async (r) => (await r.json()) as Schemas['ReviewRecord']));

  waivers = (itemId: string): Observable<readonly Waiver[]> =>
    from(send(this.fetcher, this.url(itemId, '/waivers')).then(async (r) => ((await r.json()) as Schemas['WaiverList']).waivers));

  grant = (itemId: string, form: WaiverForm): Observable<Waiver> =>
    from(
      send(this.fetcher, this.url(itemId, '/waivers'), {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ...form } satisfies Schemas['WaiverCreation']),
      }).then(async (r) => (await r.json()) as Schemas['Waiver']),
    );
}
