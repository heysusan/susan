import { Observable, of, Subject, throwError } from 'rxjs';
import type { Run, RunEvent } from '../domain/run';
import { GatewayUnreachableError, RunNotFoundError } from './errors';
import type { AgentRequest } from '../domain/agent-request';
import type { ConnectionState, RunFeed, RunList, RunRequestsGateway, RunsGateway } from './ports';
import { FollowRun, ShowRuns, type ShownRuns, type View, WatchSource } from './usecases';

const at = new Date('2026-10-13T09:00:00Z');
const run: Run = { id: 'r1', workflow: 'wf', project: null, workflowReadable: false, status: 'running', startedAt: at, finishedAt: null, steps: [] };

class FakeFeed implements RunFeed {
  events = new Subject<RunEvent>();
  states = new Subject<ConnectionState>();
  opened = 0;
  all = () => new Observable<RunEvent>((s) => { this.opened++; return this.events.subscribe(s); });
  run = this.all;
  connection = () => this.states.asObservable();
}

/** A page of the API with every run returned: `total` is the number of runs. */
const page = (...runs: Run[]): RunList => ({ runs, total: runs.length });

const gateway = (over: Partial<RunsGateway> = {}): RunsGateway => ({
  list: () => of(page(run)),
  get: () => of(run),
  source: () => of({ state: 'available', lastSyncAt: at, sources: [] }),
  ...over,
});

const request = (id: string, runId: string, state: AgentRequest['state']): AgentRequest => ({
  id, itemId: 'i', runId, kind: 'decision', question: 'A ou B ?', options: [], recommended: null, resumeStep: 's', sequence: 1,
  state, response: null, deadline: at, overdue: false,
});
const requests = (list: readonly AgentRequest[] = []): RunRequestsGateway => ({ listAll: () => of(list) });

function collect<T>(source: Observable<T>): T[] {
  const out: T[] = [];
  source.subscribe((v) => out.push(v));
  return out;
}

describe('ShowRuns', () => {
  it('shows loading, then the list, then applies feed events', () => {
    const feed = new FakeFeed();
    const views = collect(new ShowRuns(gateway(), feed, requests()).execute());
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    const last = views.at(-1) as Extract<View<ShownRuns>, { kind: 'ready' }>;
    expect(views[0]).toEqual({ kind: 'loading' });
    expect(last.value.runs[0]?.status).toBe('failed');
  });

  it('shows the failed view and closes the feed when the first read of the list fails', () => {
    const feed = new FakeFeed();
    const views = collect(new ShowRuns(gateway({ list: () => throwError(() => new GatewayUnreachableError()) }), feed, requests()).execute());
    expect(views.at(-1)).toEqual({ kind: 'failed', reason: 'unreachable' });
    expect(feed.events.observed).toBe(false);
  });

  it('lets programming errors through', () => {
    const boom = new TypeError('bug');
    let seen: unknown;
    new ShowRuns(gateway({ list: () => throwError(() => boom) }), new FakeFeed(), requests()).execute().subscribe({ error: (e) => (seen = e) });
    expect(seen).toBe(boom);
  });
});

describe('ShowRuns, the total of the API and the origin of each emission', () => {
  const shown = (views: View<ShownRuns>[]) => (views.at(-1) as Extract<View<ShownRuns>, { kind: 'ready' }>).value;

  it('carries the total of the API, which can exceed the number of runs returned', () => {
    const views = collect(new ShowRuns(gateway({ list: () => of({ runs: [run], total: 350 }) }), new FakeFeed(), requests()).execute());
    expect(shown(views)).toMatchObject({ total: 350, runs: [{ id: 'r1' }] });
  });

  it('marks the first emission as read', () => {
    const views = collect(new ShowRuns(gateway(), new FakeFeed(), requests()).execute());
    expect(shown(views).origin).toBe('read');
  });

  it('marks the emission of a feed event as event, and keeps the total', () => {
    const feed = new FakeFeed();
    const views = collect(new ShowRuns(gateway({ list: () => of({ runs: [run], total: 350 }) }), feed, requests()).execute());
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    expect(shown(views)).toMatchObject({ origin: 'event', total: 350, runs: [{ status: 'failed' }] });
  });

  it('marks the emission of the read after a cut as read, with the total of that read', () => {
    const feed = new FakeFeed();
    const r2: Run = { ...run, id: 'r2' };
    const views = collect(new ShowRuns(gateway({ list: replies(of(page(run)), of({ runs: [r2, run], total: 3 })) }), feed, requests()).execute());
    feed.states.next('connected');
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    expect(shown(views).origin).toBe('event');
    reconnect(feed);
    expect(shown(views)).toMatchObject({ origin: 'read', total: 3 });
    expect(shown(views).runs.map((r) => r.id)).toEqual(['r2', 'r1']);
  });
});

describe('ShowRuns and the requests of the runs', () => {
  const ready = (views: View<ShownRuns>[]) => (views.at(-1) as Extract<View<ShownRuns>, { kind: 'ready' }>).value.runs;
  const two = gateway({ list: () => of(page(run, { ...run, id: 'r2', status: 'failed' })) });

  it('joins each run to its request by run identifier, the open one first, and ignores requests of unknown runs', () => {
    const list = [request('r1/q1', 'r1', 'answered'), request('r1/q2', 'r1', 'open'), request('r1/q3', 'r1', 'answered'), request('x/q1', 'x', 'open')];
    const runs = ready(collect(new ShowRuns(two, new FakeFeed(), requests(list)).execute()));
    expect(runs.map((r) => [r.id, r.status, r.request ?? null])).toEqual([['r1', 'running', { id: 'r1/q2', state: 'open' }], ['r2', 'failed', null]]);
  });

  it('keeps the request of a run when a feed event changes the run', () => {
    const feed = new FakeFeed();
    const views = collect(new ShowRuns(gateway(), feed, requests([request('r1/q1', 'r1', 'open')])).execute());
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    expect(ready(views)[0]).toMatchObject({ status: 'failed', request: { id: 'r1/q1', state: 'open' } });
  });

  it('shows the runs with their own status when the requests cannot be read', () => {
    const down: RunRequestsGateway = { listAll: () => throwError(() => new GatewayUnreachableError()) };
    const runs = ready(collect(new ShowRuns(two, new FakeFeed(), down).execute()));
    expect(runs.map((r) => [r.id, r.status, r.request ?? null])).toEqual([['r1', 'running', null], ['r2', 'failed', null]]);
  });

  it('lets a programming error in the requests through', () => {
    const boom = new TypeError('bug');
    let seen: unknown;
    new ShowRuns(gateway(), new FakeFeed(), { listAll: () => throwError(() => boom) }).execute().subscribe({ error: (e) => (seen = e) });
    expect(seen).toBe(boom);
  });
});

describe('FollowRun', () => {
  type Followed = { run: Run; requests: readonly AgentRequest[] };
  const value = (views: View<Followed>[]) => (views.at(-1) as Extract<View<Followed>, { kind: 'ready' }>).value;

  it('reports an unknown run', () => {
    const views = collect(new FollowRun(gateway({ get: () => throwError(() => new RunNotFoundError('x')) }), new FakeFeed(), requests()).execute('x'));
    expect(views.at(-1)).toEqual({ kind: 'failed', reason: 'not-found' });
  });

  it('applies step events to the run and keeps its requests', () => {
    const feed = new FakeFeed();
    const views = collect(new FollowRun(gateway(), feed, requests([request('r1/q1', 'r1', 'answered')])).execute('r1'));
    feed.events.next({ type: 'step.changed', runId: 'r1', step: 's', status: 'running', at });
    expect(value(views).run.steps).toHaveLength(1);
    expect(value(views).requests.map((r) => r.id)).toEqual(['r1/q1']);
  });

  it('reads the detail again when a step fails or the run ends: the output of the step and the push come with it', () => {
    const feed = new FakeFeed();
    let reads = 0;
    const later: Run = { ...run, status: 'failed', finishedAt: at, steps: [{ name: 'init', status: 'failed', startedAt: at, finishedAt: at, output: 'boom' }],
      push: { status: 'rejected', branch: 'feature/y' } };
    const views = collect(new FollowRun(gateway({ get: () => of(reads++ === 0 ? run : later) }), feed, requests()).execute('r1'));
    feed.events.next({ type: 'step.changed', runId: 'r1', step: 'init', status: 'failed', at });
    expect(value(views).run.steps[0]?.output).toBe('boom');
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    expect(value(views).run.push?.branch).toBe('feature/y');
    expect(reads).toBe(3);
  });

  it('keeps the output of a step when an event changes it again', () => {
    const feed = new FakeFeed();
    const withOutput: Run = { ...run, steps: [{ name: 'init', status: 'failed', startedAt: at, finishedAt: at, output: 'boom' }] };
    const views = collect(new FollowRun(gateway({ get: () => of(withOutput) }), feed, requests()).execute('r1'));
    feed.events.next({ type: 'step.changed', runId: 'r1', step: 'init', status: 'failed', at });
    expect(value(views).run.steps[0]?.output).toBe('boom');
  });

  it('reads only the requests of the run', () => {
    const views = collect(new FollowRun(gateway(), new FakeFeed(), requests([request('r1/q1', 'r1', 'open'), request('x/q1', 'x', 'open')])).execute('r1'));
    expect(value(views).requests.map((r) => r.id)).toEqual(['r1/q1']);
  });

  it('shows the run without its questions when the requests cannot be read', () => {
    const down: RunRequestsGateway = { listAll: () => throwError(() => new GatewayUnreachableError()) };
    const views = collect(new FollowRun(gateway(), new FakeFeed(), down).execute('r1'));
    expect(value(views)).toEqual({ run, requests: [] });
  });
});

/** Each call of the gateway answers with the next observable of the list: a `Subject` stays open until the test answers. */
function replies<T>(...answers: Observable<T>[]): () => Observable<T> {
  let call = 0;
  return () => answers[Math.min(call++, answers.length - 1)] as Observable<T>;
}

/** The connection is lost, then comes back. */
function reconnect(feed: FakeFeed): void {
  feed.states.next('reconnecting');
  feed.states.next('connected');
}

describe('ShowRuns after a cut of the realtime connection', () => {
  const ready = (views: View<ShownRuns>[]) => (views.at(-1) as Extract<View<ShownRuns>, { kind: 'ready' }>).value.runs;
  const r2: Run = { ...run, id: 'r2', status: 'completed', finishedAt: at };

  it('reads the list of runs again over HTTP when the connection goes from reconnecting to connected', () => {
    const feed = new FakeFeed();
    let reads = 0;
    const views = collect(new ShowRuns(gateway({ list: () => of(reads++ === 0 ? page(run) : page(r2, run)) }), feed, requests()).execute());
    feed.states.next('connecting');
    feed.states.next('connected');
    expect(reads).toBe(1);
    reconnect(feed);
    expect(reads).toBe(2);
    expect(ready(views).map((r) => r.id)).toEqual(['r2', 'r1']);
  });

  it('replays on the snapshot an event received while the list is read again', () => {
    const feed = new FakeFeed();
    const second = new Subject<RunList>();
    const views = collect(new ShowRuns(gateway({ list: replies(of(page(run)), second) }), feed, requests()).execute());
    feed.states.next('connected');
    reconnect(feed);
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'completed', at });
    second.next(page(r2, run));
    second.complete();
    expect(ready(views).map((r) => [r.id, r.status])).toEqual([['r2', 'completed'], ['r1', 'completed']]);
    expect(feed.opened).toBe(1);
  });

  it('opens the feed before the first read and replays on it the events received meanwhile', () => {
    const feed = new FakeFeed();
    const first = new Subject<RunList>();
    const views = collect(new ShowRuns(gateway({ list: () => first }), feed, requests()).execute());
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    first.next(page(run));
    first.complete();
    expect(ready(views)[0]?.status).toBe('failed');
    expect(feed.opened).toBe(1);
  });

  it('emits nothing while the list is read again', () => {
    const feed = new FakeFeed();
    const views = collect(new ShowRuns(gateway({ list: replies(of(page(run)), new Subject<RunList>()) }), feed, requests()).execute());
    feed.states.next('connected');
    const before = views.length;
    reconnect(feed);
    expect(views).toHaveLength(before);
  });

  it('keeps the displayed list, held by the feed, when the read after the cut fails', () => {
    const feed = new FakeFeed();
    let reads = 0;
    const read = replies(of(page(run)), throwError(() => new GatewayUnreachableError()));
    const views = collect(new ShowRuns(gateway({ list: () => { reads++; return read(); } }), feed, requests()).execute());
    feed.states.next('connected');
    reconnect(feed);
    expect(reads).toBe(2);
    expect(views.at(-1)?.kind).toBe('ready');
    feed.events.next({ type: 'run.finished', runId: 'r1', status: 'failed', at });
    expect(ready(views)[0]?.status).toBe('failed');
    expect(feed.events.observed).toBe(true);
  });
});

describe('FollowRun after a cut of the realtime connection', () => {
  type Followed = { run: Run; requests: readonly AgentRequest[] };
  const value = (views: View<Followed>[]) => (views.at(-1) as Extract<View<Followed>, { kind: 'ready' }>).value;

  it('reads the followed run again over HTTP when the connection goes from reconnecting to connected', () => {
    const feed = new FakeFeed();
    let reads = 0;
    const done: Run = { ...run, status: 'completed', finishedAt: at };
    const views = collect(new FollowRun(gateway({ get: () => of(reads++ === 0 ? run : done) }), feed, requests()).execute('r1'));
    feed.states.next('connected');
    expect(reads).toBe(1);
    reconnect(feed);
    expect(reads).toBe(2);
    expect(value(views).run.status).toBe('completed');
  });

  it('replays on the snapshot a step event received while the run is read again', () => {
    const feed = new FakeFeed();
    const second = new Subject<Run>();
    const views = collect(new FollowRun(gateway({ get: replies(of(run), second) }), feed, requests()).execute('r1'));
    feed.states.next('connected');
    reconnect(feed);
    feed.events.next({ type: 'step.changed', runId: 'r1', step: 's', status: 'running', at });
    second.next({ ...run, push: { status: 'pushed', branch: 'feature/y' } });
    second.complete();
    expect(value(views).run.push?.branch).toBe('feature/y');
    expect(value(views).run.steps.map((s) => s.name)).toEqual(['s']);
    expect(feed.opened).toBe(1);
  });
});

describe('WatchSource', () => {
  it('rereads the source on each connection change and tolerates an unreachable API', () => {
    const feed = new FakeFeed();
    let down = false;
    const views = collect(new WatchSource(gateway({ source: () => (down ? throwError(() => new GatewayUnreachableError()) : of({ state: 'available', lastSyncAt: at, sources: [] })) }), feed).execute());
    feed.states.next('connected');
    down = true;
    feed.states.next('reconnecting');
    expect(views.map((v) => [v.connection, v.source?.state ?? null])).toEqual([['connected', 'available'], ['reconnecting', null]]);
  });
});
