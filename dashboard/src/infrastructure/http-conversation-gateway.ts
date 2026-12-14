import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { ConversationGateway } from '../application/conversation';
import type { ConversationEntry } from '../domain/conversation';
import { problemOf } from './http-requests-gateway';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

/** The API carries no sequence: the position in the response stands for it, which keeps the server order for entries without a time. */
const toEntry = (e: Schemas['ConversationEntry'], index: number): ConversationEntry => ({
  kind: e.kind,
  request: e.request,
  sequence: index + 1,
  text: e.text,
  at: e.at ? new Date(e.at) : null,
  options: e.options ?? [],
});

/** Driven Adapter: reads the conversation of a run through the API that api/openapi.yaml describes. */
export class HttpConversationGateway implements ConversationGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  conversation = (runId: string): Observable<readonly ConversationEntry[]> =>
    from(this.read(`/runs/${encodeURIComponent(runId)}/conversation`).then(async (r) => ((await r.json()) as Schemas['Conversation']).entries.map(toEntry)));

  private async read(path: string): Promise<Response> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { method: 'GET', headers: { Accept: 'application/json, application/problem+json' } });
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
