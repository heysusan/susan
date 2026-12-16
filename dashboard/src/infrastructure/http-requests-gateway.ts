import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError, type OperatorRefusal } from '../application/errors';
import type { RunRequestsGateway } from '../application/ports';
import type { RequestsGateway } from '../application/requests';
import type { AgentRequest } from '../domain/agent-request';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toRequest = (r: Schemas['Request']): AgentRequest => ({
  id: r.id,
  itemId: r.item,
  runId: r.run,
  kind: r.kind,
  question: r.question,
  options: r.options ?? [],
  recommended: r.recommended ?? null,
  resumeStep: r.resumeStep,
  sequence: r.sequence,
  state: r.state,
  response: r.response ?? null,
  deadline: new Date(r.deadline),
  overdue: r.overdue ?? false,
});

/** Driven Adapter : lit les demandes et envoie les réponses par l'API décrite par api/openapi.yaml. */
export class HttpRequestsGateway implements RequestsGateway, RunRequestsGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  listOpen = (): Observable<readonly AgentRequest[]> =>
    from(this.send('/requests?state=open', { method: 'GET' }).then(async (r) => ((await r.json()) as Schemas['RequestList']).requests.map(toRequest)));

  listAll = (): Observable<readonly AgentRequest[]> =>
    from(this.send('/requests', { method: 'GET' }).then(async (r) => ((await r.json()) as Schemas['RequestList']).requests.map(toRequest)));

  answer = (id: string, answer: string): Observable<AgentRequest> =>
    from(
      this.send(`/requests/${encodeURIComponent(id)}/answer`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ answer }),
      }).then(async (r) => toRequest((await r.json()) as Schemas['Request'])),
    );

  resume = (id: string): Observable<void> =>
    from(this.send(`/requests/${encodeURIComponent(id)}/resumption`, { method: 'POST' }).then(() => undefined));

  private async send(path: string, init: RequestInit): Promise<Response> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { ...init, headers: { Accept: 'application/json, application/problem+json', ...init.headers } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      const problem = await problemOf(response);
      throw new GatewayRejectedError(response.status, problem.code, problem.refusal);
    }
    return response;
  }
}

export async function problemOf(
  response: Response,
): Promise<{ code: string | null; refusal: OperatorRefusal | null; field?: string; paths?: readonly string[] }> {
  try {
    const body = (await response.json()) as Partial<Schemas['Problem']>;
    const r = body.refusal;
    return {
      code: typeof body.code === 'string' ? body.code : null,
      ...(typeof body.field === 'string' ? { field: body.field } : {}),
      ...(Array.isArray(body.paths) ? { paths: body.paths.filter((p): p is string => typeof p === 'string') } : {}),
      refusal: r !== undefined && typeof r.title === 'string' && typeof r.hint === 'string'
        ? { ...(typeof r.code === 'string' ? { code: r.code } : {}), title: r.title, hint: r.hint }
        : null,
    };
  } catch {
    return { code: null, refusal: null }; // corps absent ou non JSON : le statut HTTP suffit
  }
}
