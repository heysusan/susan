import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { ServersGateway } from '../application/servers';
import type { Reachability, Server } from '../domain/server';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

function toReachability(r: Schemas['Reachability']): Reachability {
  const checkedAt = new Date(r.checkedAt);
  switch (r.state) {
    case 'reachable':
      return { state: 'reachable', checkedAt };
    case 'unreachable':
      return { state: 'unreachable', reason: r.reason, checkedAt };
    case 'unknown':
      return { state: 'unknown', checkedAt };
  }
}

const toServer = (s: Schemas['ServerEntry']): Server => ({
  id: s.id,
  name: s.name,
  url: s.url,
  registeredAt: new Date(s.registeredAt),
  reachability: toReachability(s.reachability),
});

/** Driven Adapter : lit et écrit la liste des serveurs par l'API décrite par api/openapi.yaml. */
export class HttpServersGateway implements ServersGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  list = (): Observable<readonly Server[]> =>
    from(this.send('/servers', { method: 'GET' }).then(async (r) => ((await r.json()) as Schemas['ServerList']).items.map(toServer)));

  register = (name: string, url: string): Observable<Server> =>
    from(
      this.send('/servers', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ name, url }) }).then(
        async (r) => toServer((await r.json()) as Schemas['ServerEntry']),
      ),
    );

  remove = (id: string): Observable<void> =>
    from(this.send(`/servers/${encodeURIComponent(id)}`, { method: 'DELETE' }).then(() => undefined));

  private async send(path: string, init: RequestInit): Promise<Response> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { ...init, headers: { Accept: 'application/json, application/problem+json', ...init.headers } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      throw new GatewayRejectedError(response.status, await problemCode(response));
    }
    return response;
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
