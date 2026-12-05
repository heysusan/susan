import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { RunControlGateway } from '../application/run-control';
import { problemOf } from './http-requests-gateway';

/** Driven Adapter : demande l'annulation d'un run par l'API décrite par api/openapi.yaml. */
export class HttpRunControlGateway implements RunControlGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  cancel = (runId: string): Observable<void> => from(this.send(runId));

  private async send(runId: string): Promise<void> {
    let response: Response;
    try {
      response = await this.fetcher(`${this.baseUrl}/runs/${encodeURIComponent(runId)}/cancellation`, {
        method: 'POST',
        headers: { Accept: 'application/json, application/problem+json' },
      });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      const { code } = await problemOf(response);
      throw new GatewayRejectedError(response.status, code);
    }
  }
}
