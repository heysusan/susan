import { from, type Observable } from 'rxjs';
import type { BacklogGateway, DraftSpec, Idea } from '../application/backlog';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { BacklogItem, Gate } from '../domain/backlog';
import type { ChangeProgress } from '../domain/board';
import { problemOf } from './http-requests-gateway';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];

const toProgress = (p: Schemas['ChangeProgress'] | undefined): ChangeProgress | null => {
  if (p === undefined) {
    return null;
  }
  if (!p.known) {
    // ponytail: the API sends a reason whenever known is false; the fallback only satisfies the nullable schema.
    return { known: false, reason: p.reason ?? 'forge-unavailable' };
  }
  return {
    known: true,
    draftingBranch: p.draftingBranch ?? false,
    accepted: p.accepted ?? 'none',
    archived: p.archived ?? 'none',
    tasks: p.tasks,
    draftingBranchUrl: p.draftingBranchUrl,
    changeBranch: p.changeBranch,
    changeBranchUrl: p.changeBranchUrl,
    review: p.review,
  };
};

export const toItem = (i: Schemas['Item']): BacklogItem => ({
  id: i.id,
  type: i.type,
  title: i.title,
  description: i.description ?? '',
  priority: i.priority,
  project: i.project ?? null,
  change: i.change ?? null,
  status: i.status,
  blocked: i.blocked,
  runs: i.runs,
  progress: toProgress(i.progress),
  stoppedForBudget: i.stopped_for_budget,
  lastMerge: i.lastMerge,
  gated: i.gated,
});

const JSON_BODY = { 'Content-Type': 'application/json' };

/** Driven Adapter: reads and writes the backlog items through the API described by api/openapi.yaml. */
export class HttpBacklogGateway implements BacklogGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  list = (): Observable<readonly BacklogItem[]> =>
    from(this.send('/items', { method: 'GET' }).then(async (r) => ((await r.json()) as Schemas['ItemList']).items.map(toItem)));

  create = (idea: Idea): Observable<BacklogItem> => {
    const body: Schemas['ItemCreation'] = { type: 'Task', ...idea };
    return from(
      this.send('/items', { method: 'POST', headers: JSON_BODY, body: JSON.stringify(body) }).then(async (r) => toItem((await r.json()) as Schemas['Item'])),
    );
  };

  confirm = (id: string): Observable<BacklogItem> =>
    from(this.send(`/items/${encodeURIComponent(id)}/confirmation`, { method: 'POST' }).then(async (r) => toItem((await r.json()) as Schemas['Item'])));

  assignProject = (id: string, project: string): Observable<BacklogItem> => {
    const body: Schemas['ItemUpdate'] = { project };
    return from(
      this.send(`/items/${encodeURIComponent(id)}`, { method: 'PATCH', headers: JSON_BODY, body: JSON.stringify(body) }).then(async (r) => toItem((await r.json()) as Schemas['Item'])),
    );
  };

  close = (id: string, reason: string): Observable<BacklogItem> => {
    const body: Schemas['ItemClosure'] = reason === '' ? {} : { reason };
    return from(
      this.send(`/items/${encodeURIComponent(id)}/closure`, { method: 'POST', headers: JSON_BODY, body: JSON.stringify(body) }).then(async (r) =>
        toItem((await r.json()) as Schemas['Item']),
      ),
    );
  };

  start = (id: string, spec: DraftSpec): Observable<string> =>
    from(
      this.send(`/items/${encodeURIComponent(id)}/runs`, { method: 'POST', headers: JSON_BODY, body: JSON.stringify(spec) }).then(
        async (r) => ((await r.json()) as Schemas['StartedRun']).run_id,
      ),
    );

  merge = (id: string): Observable<string> =>
    from(this.send(`/items/${encodeURIComponent(id)}/merge`, { method: 'POST' }).then(async (r) => ((await r.json()) as Schemas['StartedRun']).run_id));

  getGate = (id: string): Observable<Gate> =>
    from(
      this.send(`/items/${encodeURIComponent(id)}/gate`, { method: 'GET' }).then(async (r) => {
        const gate = (await r.json()) as Schemas['Gate'];
        return { gated: gate.gated, events: gate.events.map((e) => ({ ...e, at: new Date(e.at) })) };
      }),
    );

  private async send(path: string, init: RequestInit): Promise<Response> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { ...init, headers: { Accept: 'application/json, application/problem+json', ...init.headers } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (!response.ok) {
      const problem = await problemOf(response);
      throw new GatewayRejectedError(response.status, problem.code, problem.refusal, problem.paths === undefined ? undefined : { paths: problem.paths });
    }
    return response;
  }
}
