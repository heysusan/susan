import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { OwnerRepositories, OwnerRepositoriesGateway } from '../application/client';
import type { RepositoriesGateway } from '../application/repositories';
import type { ForgeRepository } from '../domain/repositories';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toRepository = (r: Schemas['ForgeRepository']): ForgeRepository => ({
  fullName: r.fullName,
  owner: r.owner,
  name: r.name,
  private: r.private,
  archived: r.archived,
  mirror: r.mirror,
  empty: r.empty,
  project: r.project ?? null,
});

/**
 * Driven Adapter: reads every repository of the forge, or those of one owner, through GET /repositories of api/openapi.yaml,
 * page after page.
 */
export class HttpRepositoriesGateway implements RepositoriesGateway, OwnerRepositoriesGateway {
  constructor(
    private readonly baseUrl = '/api',
    private readonly fetcher: typeof fetch = (...a) => fetch(...a),
    private readonly limit = 500,
  ) {}

  all = (): Observable<readonly ForgeRepository[]> => from(this.read({}).then((r) => r.repositories));

  ofOwner = (owner: string): Observable<OwnerRepositories> => from(this.read({ owner }));

  private async read(filter: Record<string, string>): Promise<OwnerRepositories> {
    const out: ForgeRepository[] = [];
    for (let page = 1; ; page++) {
      const body = await this.page(filter, page);
      out.push(...body.repositories.map(toRepository));
      if (body.repositories.length === 0 || out.length >= body.total) {
        return { repositories: out, state: body.state };
      }
    }
  }

  private async page(filter: Record<string, string>, page: number): Promise<Schemas['RepositoryList']> {
    const query = new URLSearchParams({ ...filter, limit: String(this.limit), page: String(page) });
    let response: Response;
    try {
      response = await this.fetcher(`${this.baseUrl}/repositories?${query.toString()}`, { headers: { Accept: 'application/json, application/problem+json' } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      throw new GatewayRejectedError(response.status, null);
    }
    return (await response.json()) as Schemas['RepositoryList'];
  }
}
