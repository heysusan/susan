import { from, type Observable } from 'rxjs';
import type { Committed, ConfirmedFile, PreparationGateway } from '../application/repository-preparation';
import type { Readiness } from '../domain/readiness';
import { send } from './http-send';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const pathOf = (repository: string): string => repository.split('/').map(encodeURIComponent).join('/');

/** Driven Adapter: GET /repositories/{owner}/{repo}/readiness and POST /repositories/{owner}/{repo}/preparation. */
export class HttpPreparationGateway implements PreparationGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  readiness = (repository: string): Observable<Readiness> =>
    from(
      send(this.fetcher, `${this.baseUrl}/repositories/${pathOf(repository)}/readiness`).then(async (r) => {
        const b = (await r.json()) as Schemas['RepositoryReadiness'];
        return { repository: b.repository, branch: b.branch, ready: b.ready, checks: b.checks, proposal: b.proposal };
      }),
    );

  prepare = (repository: string, files: readonly ConfirmedFile[]): Observable<Committed> =>
    from(
      send(this.fetcher, `${this.baseUrl}/repositories/${pathOf(repository)}/preparation`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ files: [...files] } satisfies Schemas['RepositoryPreparationRequest']),
      }).then(async (r) => {
        const b = (await r.json()) as Schemas['RepositoryPreparation'];
        return { branch: b.branch, commit: b.commit ?? null };
      }),
    );
}
