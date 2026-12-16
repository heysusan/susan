import { of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BacklogItem } from '../domain/backlog';
import type { Run, RunStatus } from '../domain/run';
import type { BacklogEvent, BacklogGateway, DraftSpec, Idea } from './backlog';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from './errors';
import type { Clock, RunList, RunsGateway } from './ports';
import { REFRESH_DEBOUNCE_MS } from './requests';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./backlog');
beforeEach(async () => {
  M = await import('./backlog');
});

const item = (id: string, over: Partial<BacklogItem> = {}): BacklogItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'susan', change: id.toLowerCase().replace(/ /g, '-'),
  status: 'backlog', blocked: false, runs: [], progress: null, ...over,
});

const run = (id: string, status: RunStatus): Run => ({
  id, workflow: 'openspec-tdd/flow-propose', project: 'susan', workflowReadable: false, status,
  startedAt: new Date('2026-11-24T10:00:00Z'), finishedAt: null, steps: [],
});

class FakeBacklog implements BacklogGateway {
  getGate = () => of({ gated: false, events: [] });
  items: BacklogItem[] = [];
  reads = 0;
  listError: Error | null = null;
  createError: Error | null = null;
  confirmError: Error | null = null;
  startError: Error | null = null;
  created: Idea[] = [];
  confirmed: string[] = [];
  started: [string, DraftSpec][] = [];
  nextRun = 'run-9';

  list = (): Observable<readonly BacklogItem[]> => {
    this.reads++;
    return this.listError ? throwError(() => this.listError) : of([...this.items]);
  };

  create = (idea: Idea): Observable<BacklogItem> => {
    this.created.push(idea);
    if (this.createError) {
      return throwError(() => this.createError);
    }
    const created = item('new', { title: idea.title, description: idea.description, project: idea.project, priority: idea.priority, change: idea.change });
    this.items.push(created);
    return of(created);
  };

  confirm = (id: string): Observable<BacklogItem> => {
    this.confirmed.push(id);
    if (this.confirmError) {
      return throwError(() => this.confirmError);
    }
    this.items = this.items.map((i) => (i.id === id ? { ...i, status: 'ready' } : i));
    return of(this.items.find((i) => i.id === id) as BacklogItem);
  };

  assigned: [string, string][] = [];
  closed: [string, string][] = [];
  editError: Error | null = null;

  assignProject = (id: string, project: string): Observable<BacklogItem> => {
    this.assigned.push([id, project]);
    if (this.editError) {
      return throwError(() => this.editError);
    }
    this.items = this.items.map((i) => (i.id === id ? { ...i, project } : i));
    return of(this.items.find((i) => i.id === id) as BacklogItem);
  };

  close = (id: string, reason: string): Observable<BacklogItem> => {
    this.closed.push([id, reason]);
    if (this.editError) {
      return throwError(() => this.editError);
    }
    const found = this.items.find((i) => i.id === id) as BacklogItem;
    this.items = this.items.filter((i) => i.id !== id);
    return of(found);
  };

  /** The merge route is not read by this page: it never answers. */
  merge = (_id: string): Observable<string> => new Subject<string>();

  start = (id: string, spec: DraftSpec): Observable<string> => {
    this.started.push([id, spec]);
    if (this.startError) {
      return throwError(() => this.startError);
    }
    this.items = this.items.map((i) => (i.id === id ? { ...i, runs: [...i.runs, this.nextRun] } : i));
    return of(this.nextRun);
  };
}

class FakeRuns implements RunsGateway {
  statuses = new Map<string, RunStatus>();
  list = (): Observable<RunList> => of({ runs: [], total: 0 });
  source = (): Observable<never> => throwError(() => new GatewayUnreachableError());
  get = (id: string): Observable<Run> => {
    const status = this.statuses.get(id);
    return status === undefined ? throwError(() => new RunNotFoundError(id)) : of(run(id, status));
  };
}

class FakeClock implements Clock {
  at = new Date('2026-11-24T10:00:00Z');
  now = (): Date => this.at;
  advance(ms: number): void {
    this.at = new Date(this.at.getTime() + ms);
  }
}

const setup = () => {
  const gateway = new FakeBacklog();
  const runs = new FakeRuns();
  const clock = new FakeClock();
  const board = new M.BacklogBoard(gateway, runs, clock);
  return { gateway, runs, clock, board };
};

const cards = (board: InstanceType<typeof M.BacklogBoard>) => {
  const view = board.current;
  expect(view.kind).toBe('ready');
  return view.kind === 'ready' ? view.value.cards : [];
};

const titles = (board: InstanceType<typeof M.BacklogBoard>) => cards(board).map((c) => c.item.title);
const card = (board: InstanceType<typeof M.BacklogBoard>, id: string) => cards(board).find((c) => c.item.id === id);

describe('BacklogBoard.refresh', () => {
  it('starts loading, then lists the backlog and ready Tasks by priority then title', async () => {
    const { gateway, board } = setup();
    gateway.items = [
      item('Export CSV', { priority: 'P2' }),
      item('Audit', { priority: 'P0', status: 'ready' }),
      item('Badge', { priority: 'P2' }),
      item('Bug report', { type: 'Bug', priority: 'P0' }),
      item('Started', { priority: 'P0', status: 'in-progress', change: 'taken-change' }),
    ];
    expect(board.current.kind).toBe('loading');

    await board.refresh();

    expect(titles(board)).toEqual(['Audit', 'Badge', 'Export CSV']);
  });

  it('keeps the change name of every item read, shown or not, as taken', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Idea', { change: 'idea' }), item('Started', { status: 'in-progress', change: 'taken-change' })];

    await board.refresh();

    const view = board.current;
    expect(view.kind === 'ready' && [...view.value.takenChanges].sort()).toEqual(['idea', 'taken-change']);
  });

  it('drops the card of an item that left the backlog at the next read', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit'), item('Badge')];
    await board.refresh();

    gateway.items = [item('Audit', { status: 'awaiting-answer' }), item('Badge')];
    await board.refresh();

    expect(titles(board)).toEqual(['Badge']);
  });

  it('gives each card the status of its last run, and none without a run', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [item('Audit', { runs: ['run-1', 'run-2'] }), item('Badge')];
    runs.statuses.set('run-1', 'failed');
    runs.statuses.set('run-2', 'running');

    await board.refresh();

    expect(card(board, 'Audit')?.lastRun).toEqual({ kind: 'listed', id: 'run-2', status: 'running' });
    expect(card(board, 'Badge')?.lastRun).toEqual({ kind: 'none' });
  });

  it('fails when the first read fails, and keeps the cards it has when a later read fails', async () => {
    const { gateway, board } = setup();
    gateway.listError = new GatewayUnreachableError();
    await board.refresh();
    expect(board.current).toEqual({ kind: 'failed', reason: 'unreachable' });

    gateway.listError = null;
    gateway.items = [item('Audit')];
    await board.refresh();
    gateway.listError = new GatewayRejectedError(500, 'internal_error');
    await board.refresh();

    expect(titles(board)).toEqual(['Audit']);
  });
});

describe('BacklogBoard.capture', () => {
  const idea: Idea = { title: 'Export CSV des runs', description: 'Pour le tableur.', project: 'susan', priority: 'P1', change: 'export-csv-des-runs' };

  it('sends the title, the description, the project, the priority and the change name, and shows the new card', async () => {
    const { gateway, board } = setup();
    await board.refresh();

    const outcome = await board.capture(idea);

    expect(gateway.created).toEqual([idea]);
    expect(outcome).toMatchObject({ kind: 'captured', item: { type: 'Task', change: 'export-csv-des-runs', status: 'backlog' } });
    expect(titles(board)).toEqual(['Export CSV des runs']);
  });

  it('reports a refusal as a failure', async () => {
    const { gateway, board } = setup();
    gateway.createError = new GatewayRejectedError(403, 'cross_site_request');
    expect(await board.capture(idea)).toEqual({ kind: 'failed', reason: 'cross-site' });
  });
});

describe('BacklogBoard.confirm', () => {
  it('confirms the item, and its card shows it ready', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit')];
    await board.refresh();

    const outcome = await board.confirm('Audit');

    expect(gateway.confirmed).toEqual(['Audit']);
    expect(outcome).toMatchObject({ kind: 'confirmed', item: { id: 'Audit', status: 'ready' } });
    expect(card(board, 'Audit')?.item.status).toBe('ready');
  });

  it.each([
    ['cross_site_request', 'cross-site'],
    ['item_not_found', 'item-not-found'],
    ['change_missing', 'change-missing'],
    ['change_not_valid', 'change-not-valid'],
    ['not_in_backlog', 'not-in-backlog'],
    ['no_forge_repository', 'no-forge-repository'],
    ['internal_error', 'rejected'],
    [null, 'rejected'],
  ])('gives the failure of the Problem code %s', async (code, reason) => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit')];
    await board.refresh();
    gateway.confirmError = new GatewayRejectedError(422, code);

    expect(await board.confirm('Audit')).toEqual({ kind: 'failed', reason });
    expect(card(board, 'Audit')?.item.status).toBe('backlog');
  });

  it('reports a network failure as unreachable', async () => {
    const { gateway, board } = setup();
    gateway.confirmError = new GatewayUnreachableError();
    expect(await board.confirm('Audit')).toEqual({ kind: 'failed', reason: 'unreachable' });
  });

  it('lets a programming error rise', async () => {
    const { gateway, board } = setup();
    gateway.confirmError = new TypeError('bug');
    await expect(board.confirm('Audit')).rejects.toThrow('bug');
  });
});

describe('BacklogBoard.draft', () => {
  const idea = item('Export CSV des runs', { change: 'export-csv-des-runs', description: 'Pour le tableur.' });

  it('starts openspec-tdd/flow-propose with the project, the change name and the idea as request', async () => {
    const { gateway, board } = setup();
    gateway.items = [idea];
    await board.refresh();

    const outcome = await board.draft(idea);

    expect(M.DRAFTING_WORKFLOW).toBe('openspec-tdd/flow-propose');
    expect(gateway.started).toEqual([
      ['Export CSV des runs', {
        project: 'susan',
        workflow: 'openspec-tdd/flow-propose',
        inputs: { change: 'export-csv-des-runs', request: 'Export CSV des runs\n\nPour le tableur.' },
      }],
    ]);
    expect(outcome).toEqual({ kind: 'started', runId: 'run-9' });
  });

  it('shows a launched run as pending while the runs API does not list it, for 30 s', async () => {
    const { gateway, clock, board } = setup();
    gateway.items = [idea];
    await board.refresh();

    await board.draft(idea);
    expect(card(board, idea.id)?.lastRun).toEqual({ kind: 'launched', id: 'run-9' });

    clock.advance(10_000);
    await board.refresh();
    expect(card(board, idea.id)?.lastRun).toEqual({ kind: 'launched', id: 'run-9' });
  });

  it('shows the run as not found 30 s after its launch', async () => {
    const { gateway, clock, board } = setup();
    gateway.items = [idea];
    await board.refresh();
    await board.draft(idea);

    clock.advance(31_000);
    await board.refresh();

    expect(card(board, idea.id)?.lastRun).toEqual({ kind: 'not-found', id: 'run-9' });
  });

  it('shows the run as not found on a new board, as after a reload', async () => {
    const { gateway, runs, clock } = setup();
    gateway.items = [item('Export CSV des runs', { runs: ['run-9'] })];
    const board = new M.BacklogBoard(gateway, runs, clock);

    await board.refresh();

    expect(card(board, 'Export CSV des runs')?.lastRun).toEqual({ kind: 'not-found', id: 'run-9' });
  });

  it('keeps the refusal of the operator when the run did not start', async () => {
    const { gateway, board } = setup();
    const refusal = { title: 'Identifiants manquants', hint: 'Créez le fichier.' };
    gateway.startError = new GatewayRejectedError(502, 'run_not_started', refusal);
    expect(await board.draft(idea)).toEqual({ kind: 'not-started', refusal });

    gateway.startError = new GatewayRejectedError(502, 'run_not_started');
    expect(await board.draft(idea)).toEqual({ kind: 'not-started', refusal: null });
  });

  it('gives the failure of the Problem code', async () => {
    const { gateway, board } = setup();
    gateway.startError = new GatewayRejectedError(409, 'not_in_backlog');
    expect(await board.draft(idea)).toEqual({ kind: 'failed', reason: 'not-in-backlog' });
    gateway.startError = new GatewayUnreachableError();
    expect(await board.draft(idea)).toEqual({ kind: 'failed', reason: 'unreachable' });
  });
});

describe('BacklogBoard.follow', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('reads the items once for a burst of three events', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit')];
    const changes = new Subject<BacklogEvent>();
    const subscription = board.follow({ changes: () => changes });

    changes.next({ type: 'item' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS / 5);
    changes.next({ type: 'run', runId: 'run-1' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS / 5);
    changes.next({ type: 'item' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);

    expect(gateway.reads).toBe(1);
    expect(titles(board)).toEqual(['Audit']);
    subscription.unsubscribe();
  });

  it('reads again on the end of a run that no card showed yet, and shows the run as ended', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [item('Audit')];
    await board.refresh();
    const changes = new Subject<BacklogEvent>();
    const subscription = board.follow({ changes: () => changes });

    gateway.items = [item('Audit', { runs: ['run-other-page'] })];
    runs.statuses.set('run-other-page', 'completed');
    changes.next({ type: 'run', runId: 'run-other-page' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);

    expect(gateway.reads).toBe(2);
    expect(card(board, 'Audit')?.lastRun).toEqual({ kind: 'listed', id: 'run-other-page', status: 'completed' });
    subscription.unsubscribe();
  });
});

describe('backlogFailureOf', () => {
  it('maps the Problem code cross_site_request to cross-site', () => {
    expect(M.backlogFailureOf(new GatewayRejectedError(403, 'cross_site_request'))).toBe('cross-site');
  });

  it('rethrows an error that is not an error of a gateway', () => {
    const bug = new TypeError('bug');
    expect(() => M.backlogFailureOf(bug)).toThrow(bug);
  });
});

describe('BacklogBoard.assignProject and close', () => {
  it('gives a project to an item without one, and its card shows it', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit', { project: null })];
    await board.refresh();

    expect(await board.assignProject('Audit', 'susan')).toEqual({ kind: 'done' });
    expect(gateway.assigned).toEqual([['Audit', 'susan']]);
    expect(card(board, 'Audit')?.item.project).toBe('susan');
  });

  it('closes an item with its reason, and its card leaves the backlog', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit'), item('Kept')];
    await board.refresh();

    expect(await board.close('Audit', 'test')).toEqual({ kind: 'done' });
    expect(gateway.closed).toEqual([['Audit', 'test']]);
    expect(card(board, 'Audit')).toBeUndefined();
    expect(card(board, 'Kept')).toBeDefined();
  });

  it.each([
    ['project_already_set', 'project-already-set'],
    ['item_closed', 'item-closed'],
    ['item_not_found', 'item-not-found'],
    ['cross_site_request', 'cross-site'],
  ])('gives the failure of the Problem code %s', async (code, reason) => {
    const { gateway, board } = setup();
    gateway.editError = new GatewayRejectedError(409, code);

    expect(await board.assignProject('Audit', 'susan')).toEqual({ kind: 'failed', reason });
    expect(await board.close('Audit', '')).toEqual({ kind: 'failed', reason });
  });
});
