import { firstValueFrom, of } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { WatchSource } from '../application/usecases';
import { HttpRunsGateway } from './http-gateway';
import { MercureConnection } from './mercure-connection';
import { type EventSourceLike, MercureFeed, parseMessage } from './mercure-feed';

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const summary = { id: 'r1', workflow: 'wf', project: 'park', workflowReadable: true, status: 'running', startedAt: '2026-10-13T09:00:00Z', finishedAt: null, durationMs: 5 };

describe('HttpRunsGateway', () => {
  it('maps the state of each source', async () => {
    const gw = new HttpRunsGateway('/api', async () => json({
      state: 'available', lastSyncAt: '2026-10-13T09:00:00Z',
      sources: [{ name: 'states', state: 'available', lastSyncAt: '2026-10-13T09:00:00Z' }, { name: 'otlp', state: 'disabled', lastSyncAt: null }],
    }));
    const source = await firstValueFrom(gw.source());
    expect(source.sources).toEqual([
      { name: 'states', state: 'available', lastSyncAt: new Date('2026-10-13T09:00:00Z') },
      { name: 'otlp', state: 'disabled', lastSyncAt: null },
    ]);
  });

  it('maps the OpenAPI payload to domain runs', async () => {
    const gw = new HttpRunsGateway('/api', async () => json({ items: [summary], total: 350, limit: 200, offset: 0 }));
    const { runs: [run], total } = await firstValueFrom(gw.list());
    expect(total).toBe(350);
    expect(run).toMatchObject({ id: 'r1', project: 'park', startedAt: new Date('2026-10-13T09:00:00Z'), finishedAt: null, steps: [] });
  });

  it('keeps the warnings of the stack and the failure before awf of a run', async () => {
    const warnings = [{ service: 'db', feature: 'published_port', reason: 'r', detail: '5432:5432' }];
    const failure = { reason: 'WorkspaceCloneFailed', message: 'm' };
    const gw = new HttpRunsGateway('/api', async () => json({ ...summary, steps: [], warnings, failure }));
    expect(await firstValueFrom(gw.get('r1'))).toMatchObject({ warnings, failure });
    const plain = await firstValueFrom(new HttpRunsGateway('/api', async () => json({ ...summary, steps: [] })).get('r1'));
    expect('warnings' in plain || 'failure' in plain).toBe(false);
  });

  it('keeps the push of a run and the output of a failed step', async () => {
    const push = { status: 'pushed' as const, branch: 'feature/x', commit: 'c1' };
    const steps = [{ name: 'init', status: 'failed' as const, startedAt: null, finishedAt: null, output: 'boom' }];
    const gw = new HttpRunsGateway('/api', async () => json({ ...summary, steps, push }));
    const run = await firstValueFrom(gw.get('r1'));
    expect(run.push).toEqual(push);
    expect(run.steps[0]?.output).toBe('boom');
  });

  it('keeps the exit code, the tokens and the lost messages of a run, and leaves them out when absent', async () => {
    const report = { exitCode: 1, usage: { total: 1200, input: 800, output: 300, cache: 100 }, lostMessages: { agent: 2 } };
    const gw = new HttpRunsGateway('/api', async () => json({ ...summary, steps: [], ...report }));
    expect(await firstValueFrom(gw.get('r1'))).toMatchObject(report);
    const plain = await firstValueFrom(new HttpRunsGateway('/api', async () => json({ ...summary, steps: [] })).get('r1'));
    expect('exitCode' in plain || 'usage' in plain || 'lostMessages' in plain).toBe(false);
  });

  it('keeps the time of the request and the resumption links of a run, and leaves them out when absent', async () => {
    const links = { requestedAt: '2026-10-13T08:59:00Z', resumes: { run: 'r0', from: 'check' }, resumedBy: { run: 'r2', requestedAt: '2026-10-13T09:10:00Z' } };
    const gw = new HttpRunsGateway('/api', async () => json({ ...summary, steps: [], ...links }));
    expect(await firstValueFrom(gw.get('r1'))).toMatchObject({
      requestedAt: new Date('2026-10-13T08:59:00Z'), resumes: { run: 'r0', from: 'check' }, resumedBy: { run: 'r2', requestedAt: new Date('2026-10-13T09:10:00Z') },
    });
    const unknownTime = await firstValueFrom(new HttpRunsGateway('/api', async () => json({ ...summary, steps: [], resumedBy: { run: 'r2' } })).get('r1'));
    expect(unknownTime.resumedBy).toEqual({ run: 'r2', requestedAt: null });
    const plain = await firstValueFrom(new HttpRunsGateway('/api', async () => json({ ...summary, steps: [] })).get('r1'));
    expect('requestedAt' in plain || 'resumes' in plain || 'resumedBy' in plain).toBe(false);
  });

  it('maps a network failure to an unreachable error with its cause', async () => {
    const cause = new TypeError('network');
    const gw = new HttpRunsGateway('/api', async () => { throw cause; });
    await expect(firstValueFrom(gw.list())).rejects.toMatchObject({ constructor: GatewayUnreachableError, cause });
  });

  it('maps 404 on a run and other failures', async () => {
    const notFound = new HttpRunsGateway('/api', async () => json({ code: 'run_not_found' }, 404));
    await expect(firstValueFrom(notFound.get('x'))).rejects.toBeInstanceOf(RunNotFoundError);
    const broken = new HttpRunsGateway('/api', async () => new Response('<html>', { status: 500 }));
    await expect(firstValueFrom(broken.list())).rejects.toMatchObject({ constructor: GatewayRejectedError, status: 500, code: null });
  });
});

class FakeEventSource implements EventSourceLike {
  static all: FakeEventSource[] = [];
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  private listener: ((e: MessageEvent<string>) => void) | null = null;
  closed = false;
  constructor(readonly url: string) { FakeEventSource.all.push(this); }
  addEventListener(_: 'message', l: (e: MessageEvent<string>) => void) { this.listener = l; }
  close() { this.closed = true; this.readyState = 2; }
  emit(data: string, id = '') { this.listener?.({ data, lastEventId: id } as MessageEvent<string>); }
}

const started = JSON.stringify({ type: 'run.started', runId: 'r1', workflow: 'wf', at: '2026-10-13T09:00:00Z' });
const runFinished = JSON.stringify({ type: 'run.finished', runId: 'r1', status: 'succeeded', at: '2026-10-13T09:05:00Z' });
const requestOpened = JSON.stringify({ type: 'request.opened', requestId: 'q', itemId: 'a', runId: 'r1', kind: 'decision', question: '?', deadline: '2026-11-02T10:00:00Z', at: '2026-11-02T09:00:00Z' });
const shared = () => {
  const connectionWarn = vi.fn();
  const feedWarn = vi.fn();
  const connection = new MercureConnection('/hub', (u) => new FakeEventSource(u), (n) => 10 * (n + 1), connectionWarn);
  return { connectionWarn, feedWarn, feed: new MercureFeed(connection, feedWarn) };
};

describe('parseMessage', () => {
  it('keeps the project of a started message when there is one, and leaves it out otherwise', () => {
    const withProject = parseMessage(JSON.stringify({ type: 'run.started', runId: 'r1', workflow: 'wf', project: 'park', at: '2026-10-13T09:00:00Z' }));
    expect(withProject).toMatchObject({ type: 'run.started', project: 'park' });
    expect(parseMessage(started)).not.toHaveProperty('project');
  });

  it('rejects invalid JSON with its cause, and unknown types', () => {
    expect(() => parseMessage('{')).toThrowError(expect.objectContaining({ name: 'MalformedMessageError', cause: expect.any(SyntaxError) }));
    expect(() => parseMessage(JSON.stringify({ type: 'x', runId: 'r', at: '2026-10-13T09:00:00Z' }))).toThrow();
  });
});

describe('MercureFeed', () => {
  beforeEach(() => { FakeEventSource.all = []; });

  it('delivers parsed events and skips malformed ones with a single warning from the connection', () => {
    const { connectionWarn, feedWarn, feed } = shared();
    const seen: string[] = [];
    feed.all().subscribe((e) => seen.push(e.type));
    FakeEventSource.all[0]?.emit('nope');
    FakeEventSource.all[0]?.emit(started);
    expect(seen).toEqual(['run.started']);
    expect(connectionWarn).toHaveBeenCalledOnce();
    expect(feedWarn).not.toHaveBeenCalled();
  });

  it('receives only the run message when a request message comes first, without warning', () => {
    const { connectionWarn, feedWarn, feed } = shared();
    const seen: string[] = [];
    feed.all().subscribe((e) => seen.push(e.type));
    FakeEventSource.all[0]?.emit(requestOpened);
    FakeEventSource.all[0]?.emit(runFinished);
    expect(seen).toEqual(['run.finished']);
    expect(connectionWarn).not.toHaveBeenCalled();
    expect(feedWarn).not.toHaveBeenCalled();
  });

  it('follows one run on the shared connection, filtered by run id', () => {
    const { feed } = shared();
    const seen: string[] = [];
    feed.run('r1').subscribe((e) => seen.push(e.runId));
    feed.run('r2').subscribe();
    expect(FakeEventSource.all).toHaveLength(1);
    FakeEventSource.all[0]?.emit(JSON.stringify({ type: 'run.finished', runId: 'r2', status: 'succeeded', at: '2026-10-13T09:05:00Z' }));
    FakeEventSource.all[0]?.emit(runFinished);
    expect(seen).toEqual(['r1']);
  });

  it('lets WatchSource read the connected state of the shared connection', () => {
    const { feed } = shared();
    const gateway = { source: () => of({ state: 'available' as const, lastSyncAt: null, sources: [] }) } as unknown as RunsGateway;
    const states: string[] = [];
    new WatchSource(gateway, feed).execute().subscribe((v) => states.push(v.connection));
    const sub = feed.all().subscribe();
    FakeEventSource.all[0]?.onopen?.(new Event('open'));
    expect(states.at(-1)).toBe('connected');
    sub.unsubscribe();
  });
});
