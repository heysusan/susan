import { from, type Observable } from 'rxjs';
import type { Estimate, EstimateGateway } from '../application/board';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

/** Driven Adapter: reads the estimate of a launch through GET /estimates of api/openapi.yaml. */
export class HttpEstimateGateway implements EstimateGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  estimate = (project: string, workflow: string): Observable<Estimate> => from(this.read(project, workflow));

  private async read(project: string, workflow: string): Promise<Estimate> {
    const query = new URLSearchParams({ project, workflow });
    let response: Response;
    try {
      response = await this.fetcher(`${this.baseUrl}/estimates?${query.toString()}`, { headers: { Accept: 'application/json, application/problem+json' } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      throw new GatewayRejectedError(response.status, null);
    }
    const body = (await response.json()) as Schemas['Estimate'];
    return { runs: body.runs, median: body.median };
  }
}
