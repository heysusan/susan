import { from, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from '../application/errors';
import type { RunList, RunsGateway } from '../application/ports';
import type { Run, Source, Step } from '../domain/run';
import type { components } from './openapi.gen';

type Schemas = components['schemas'];
const date = (value: string | null): Date | null => (value === null ? null : new Date(value));

const toStep = (s: Schemas['Step']): Step => ({ ...s, startedAt: date(s.startedAt), finishedAt: date(s.finishedAt) });
const toRun = (r: Schemas['RunSummary'] & Partial<Pick<Schemas['RunDetail'], 'steps' | 'warnings' | 'failure' | 'exitCode' | 'usage' | 'lostMessages' | 'requestedAt' | 'resumes' | 'resumedBy' | 'push'>>): Run => ({
  id: r.id,
  workflow: r.workflow,
  project: r.project,
  workflowReadable: r.workflowReadable,
  status: r.status,
  startedAt: new Date(r.startedAt),
  finishedAt: date(r.finishedAt),
  steps: (r.steps ?? []).map(toStep),
  ...(r.warnings === undefined ? {} : { warnings: r.warnings }),
  ...(r.failure === undefined ? {} : { failure: r.failure }),
  ...(r.push === undefined ? {} : { push: r.push }),
  ...(r.exitCode === undefined ? {} : { exitCode: r.exitCode }),
  ...(r.usage === undefined ? {} : { usage: r.usage }),
  ...(r.lostMessages === undefined ? {} : { lostMessages: r.lostMessages }),
  ...(r.requestedAt === undefined ? {} : { requestedAt: new Date(r.requestedAt) }),
  ...(r.resumes === undefined ? {} : { resumes: r.resumes }),
  ...(r.resumedBy === undefined ? {} : { resumedBy: { run: r.resumedBy.run, requestedAt: date(r.resumedBy.requestedAt ?? null) } }),
  ...(r.cancellation_cause === undefined ? {} : { cancelCause: r.cancellation_cause }),
});

/** Driven Adapter : lit l'API décrite par api/openapi.yaml. */
export class HttpRunsGateway implements RunsGateway {
  constructor(private readonly baseUrl = '/api', private readonly fetcher: typeof fetch = (...a) => fetch(...a)) {}

  list = (): Observable<RunList> =>
    from(this.read<Schemas['RunPage']>('/runs?limit=200').then((page) => ({ runs: page.items.map(toRun), total: page.total })));

  get = (id: string): Observable<Run> =>
    from(this.read<Schemas['RunDetail']>(`/runs/${encodeURIComponent(id)}`, id).then(toRun));

  source = (): Observable<Source> =>
    from(this.read<Schemas['Source']>('/source').then((s) => ({ state: s.state, lastSyncAt: date(s.lastSyncAt), sources: s.sources.map((e) => ({ ...e, lastSyncAt: date(e.lastSyncAt) })) })));

  private async read<T>(path: string, runId?: string): Promise<T> {
    let response: Response;
    try {
      response = await this.fetcher(this.baseUrl + path, { headers: { Accept: 'application/json, application/problem+json' } });
    } catch (cause) {
      throw new GatewayUnreachableError({ cause });
    }
    if (response.ok) {
      return (await response.json()) as T;
    }
    if (response.status === 404 && runId !== undefined) {
      throw new RunNotFoundError(runId);
    }
    throw new GatewayRejectedError(response.status, await problemCode(response));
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
