import { BehaviorSubject, of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { LAUNCH_GRACE_MS, type BacklogItem, type Gate, type GateEvent, type LastMerge } from '../domain/backlog';
import type { KanbanBoard, KanbanFilter, KanbanItem, RunProgress } from '../domain/kanban';
import { COLUMNS, designStageOf, type ChangeProgress, type Column } from '../domain/board';
import type { Run, RunStatus } from '../domain/run';
import type { BacklogEvent, BacklogGateway, DraftSpec, Idea } from './backlog';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from './errors';
import { InMemoryKanban } from './in-memory-kanban';
import type { KanbanGateway } from './kanban';
import type { Clock, RunList, RunsGateway } from './ports';
import { REFRESH_DEBOUNCE_MS } from './requests';
import type { View } from './usecases';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let M: typeof import('./board');
beforeEach(async () => {
  M = await import('./board');
});

const progress = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}): ChangeProgress => ({
  known: true, draftingBranch: false, accepted: 'none', archived: 'none', tasks: null, draftingBranchUrl: null, changeBranch: null, changeBranchUrl: null, review: null, ...over,
});

const item = (id: string, over: Partial<KanbanItem> = {}): KanbanItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'susan', change: id.toLowerCase().replace(/ /g, '-'),
  status: 'backlog', blocked: false, runs: [], progress: progress(), repository: null, client: null, milestone: null, buildBranch: null, ...over,
});

const run = (id: string, status: RunStatus): Run => ({
  id, workflow: 'openspec-tdd/flow-propose', project: 'susan', workflowReadable: false, status,
  startedAt: new Date('2026-11-24T10:00:00Z'), finishedAt: null, steps: [],
});

class FakeBacklog implements BacklogGateway {
  items: BacklogItem[] = [];
  reads = 0;
  startError: Error | null = null;
  started: [string, DraftSpec][] = [];
  nextRun = 'run-9';

  list = (): Observable<readonly BacklogItem[]> => {
    this.reads++;
    return of([...this.items]);
  };

  create = (_idea: Idea): Observable<BacklogItem> => throwError(() => new GatewayUnreachableError());

  confirm = (id: string): Observable<BacklogItem> => {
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

  start = (id: string, spec: DraftSpec): Observable<string> => {
    this.started.push([id, spec]);
    if (this.startError) {
      return throwError(() => this.startError);
    }
    this.items = this.items.map((i) => (i.id === id ? { ...i, runs: [...i.runs, this.nextRun] } : i));
    return of(this.nextRun);
  };

  /** Every item whose merge was posted, in order; `mergeError` makes the next ones fail. */
  merged: string[] = [];
  mergeError: Error | null = null;

  merge = (id: string): Observable<string> => {
    this.merged.push(id);
    if (this.mergeError) {
      return throwError(() => this.mergeError);
    }
    this.items = this.items.map((i) => (i.id === id ? { ...i, runs: [...i.runs, this.nextRun] } : i));
    return of(this.nextRun);
  };

  /** The gate of each item, by id; an item absent reads as not gated, with no event. Every id read, in order. */
  gates = new Map<string, Gate>();
  gateReads: string[] = [];

  getGate = (id: string): Observable<Gate> => {
    this.gateReads.push(id);
    return of(this.gates.get(id) ?? { gated: false, events: [] });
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

class FakeEstimates {
  calls: [string, string][] = [];
  answer: import('./board').Estimate | Error = { runs: 0, median: null };
  estimate = (project: string, workflow: string): Observable<import('./board').Estimate> => {
    this.calls.push([project, workflow]);
    const answer = this.answer;
    return answer instanceof Error ? throwError(() => answer) : of(answer);
  };
}

class FakeClock implements Clock {
  at = new Date('2026-11-24T10:00:00Z');
  now = (): Date => this.at;
}

type Board = InstanceType<typeof M.ChangeBoard>;

const setup = () => {
  const gateway = new FakeBacklog();
  const runs = new FakeRuns();
  const clock = new FakeClock();
  const estimates = new FakeEstimates();
  const progresses = new Map<string, RunProgress>();
  const kanban = new InMemoryKanban(gateway.list, (id) => runs.statuses.get(id) ?? null, () => null, (id) => progresses.get(id) ?? null);
  const board = new M.ChangeBoard(gateway, kanban, estimates, clock);
  return { gateway, estimates, runs, clock, board, kanban, progresses };
};

const columnsOf = (view: View<import('./board').BoardView>) => {
  expect(view.kind).toBe('ready');
  return view.kind === 'ready' ? view.value.columns : new Map();
};

const titlesIn = (board: Board, column: Column): string[] => (columnsOf(board.current).get(column) ?? []).map((c: { item: BacklogItem }) => c.item.title);

const cardOf = (view: View<import('./board').BoardView>, id: string) =>
  [...columnsOf(view).values()].flat().find((c: { item: BacklogItem }) => c.item.id === id);

const noFeed = { changes: (): Observable<BacklogEvent> => new Subject<BacklogEvent>() };

describe('ChangeBoard.refresh', () => {
  it('puts each Task in its column, by priority then title, and keeps every column present', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [
      item('Idea B', { priority: 'P2' }),
      item('Idea A', { priority: 'P0' }),
      item('Drafted', { progress: progress({ draftingBranch: true }) }),
      item('Ready', { status: 'ready' }),
      item('Ready running', { status: 'ready', runs: ['run-1'] }),
      item('Applying', { status: 'in-progress' }),
      item('Reviewing', { status: 'in-review' }),
      item('Bug report', { type: 'Bug', status: 'ready' }),
    ];
    runs.statuses.set('run-1', 'running');

    await board.refresh();

    expect([...columnsOf(board.current).keys()]).toEqual([...COLUMNS]);
    expect(titlesIn(board, 'idea')).toEqual(['Idea A', 'Idea B']);
    expect(titlesIn(board, 'design')).toEqual(['Drafted']);
    expect(titlesIn(board, 'ready')).toEqual(['Ready']);
    expect(titlesIn(board, 'in-progress')).toEqual(['Applying', 'Ready running']);
    expect(titlesIn(board, 'awaiting-answer')).toEqual([]);
    expect(titlesIn(board, 'in-review')).toEqual(['Reviewing']);
    expect(titlesIn(board, 'done')).toEqual([]);
    expect(cardOf(board.current, 'Ready running')).toMatchObject({ column: 'in-progress', lastRun: { kind: 'listed', id: 'run-1', status: 'running' } });
  });
});

describe('ChangeBoard.select', () => {
  const NO: KanbanFilter = { clients: [], repositories: [], priorities: [], milestone: null };

  it('reads the board with the filter it is given and keeps the order of the server', async () => {
    const { gateway, board, kanban } = setup();
    const due = (d: string) => ({ id: 1, title: 'v1', dueOn: new Date(d), state: 'open' as const, late: false });
    gateway.items = [
      item('Alpha', { priority: 'P1', client: 'acme', milestone: due('2026-12-20T00:00:00Z') }),
      item('Zeta', { priority: 'P1', client: 'acme', milestone: due('2026-12-01T00:00:00Z') }),
      item('Other', { priority: 'P1', client: 'beta' }),
    ];

    await board.select({ ...NO, clients: ['acme'] });

    expect(kanban.calls.at(-1)).toEqual({ filter: { ...NO, clients: ['acme'] }, perColumn: 20 });
    expect(titlesIn(board, 'idea')).toEqual(['Zeta', 'Alpha']);
    const view = board.current.kind === 'ready' ? board.current.value : null;
    expect(view?.totals.get('idea')).toBe(2);
    expect(view?.clients).toEqual([{ client: 'acme', cards: 2 }, { client: 'beta', cards: 1 }]);
  });

  it('keeps the filter for the next reads', async () => {
    const { board, kanban } = setup();
    await board.select({ ...NO, priorities: ['P0'] });
    await board.refresh();
    expect(kanban.calls.map((c) => c.filter.priorities)).toEqual([['P0'], ['P0']]);
  });

  it('shows 20 cards a column, then 20 more in the column whose « more » is asked, the others staying cut', async () => {
    const { gateway, board, kanban } = setup();
    gateway.items = [
      ...Array.from({ length: 25 }, (_, i) => item(`Idea ${String(i).padStart(2, '0')}`)),
      ...Array.from({ length: 22 }, (_, i) => item(`Ready ${String(i).padStart(2, '0')}`, { status: 'ready' })),
    ];
    await board.refresh();
    expect(titlesIn(board, 'idea')).toHaveLength(20);
    expect(titlesIn(board, 'ready')).toHaveLength(20);

    await board.showMore('idea');

    expect(kanban.calls.at(-1)?.perColumn).toBe(40);
    expect(titlesIn(board, 'idea')).toHaveLength(25);
    expect(titlesIn(board, 'ready')).toHaveLength(20);
    const view = board.current.kind === 'ready' ? board.current.value : null;
    expect(view?.totals.get('ready')).toBe(22);
  });

  it('shows no more than the 200 cards the server serves a column', async () => {
    const { board, kanban } = setup();
    for (let i = 0; i < 12; i++) {
      await board.showMore('idea');
    }
    expect(Math.max(...kanban.calls.map((c) => c.perColumn ?? 0))).toBe(200);
    expect(board.canShowMore('idea')).toBe(false);
    expect(board.canShowMore('done')).toBe(true);
  });

  it('goes back to 20 cards a column when the filter changes', async () => {
    const { board, kanban } = setup();
    await board.showMore('idea');
    await board.select({ ...NO, clients: ['acme'] });
    expect(kanban.calls.at(-1)?.perColumn).toBe(20);
  });

  it('drops a read that answers after a later one', async () => {
    const answers: Subject<KanbanBoard>[] = [];
    const slow: KanbanGateway = { ...new InMemoryKanban(() => of([]), () => null), board: () => {
      const s = new Subject<KanbanBoard>();
      answers.push(s);
      return s;
    } };
    const board = new M.ChangeBoard(new FakeBacklog(), slow, new FakeEstimates(), new FakeClock());
    const boardWith = (title: string): KanbanBoard => ({
      columns: COLUMNS.map((id) => ({ id, total: id === 'idea' ? 1 : 0, cards: id === 'idea' ? [{ item: item(title), lastRun: null }] : [] })),
      clients: [],
    });
    const first = board.select({ ...NO, clients: ['acme'] });
    const second = board.select({ ...NO, clients: ['beta'] });
    answers[1]!.next(boardWith('Beta'));
    answers[1]!.complete();
    await second;
    answers[0]!.next(boardWith('Acme'));
    answers[0]!.complete();
    await first;
    expect(titlesIn(board, 'idea')).toEqual(['Beta']);
  });
});

describe('ChangeBoard.launch', () => {
  it('sends openspec-tdd/flow-propose with the change and the request, and shows the card in design with the launched run before the next read', async () => {
    const { gateway, board } = setup();
    const idea = item('Export CSV des runs', { change: 'export-csv', description: 'Pour le tableur.' });
    gateway.items = [idea];
    await board.refresh();
    const seen: { reads: number; view: View<import('./board').BoardView> }[] = [];
    const subscription = board.state$().subscribe((view) => seen.push({ reads: gateway.reads, view }));

    const outcome = await board.launch(idea, 'draft');

    expect(gateway.started).toEqual([
      ['Export CSV des runs', {
        project: 'susan',
        workflow: 'openspec-tdd/flow-propose',
        inputs: { change: 'export-csv', request: 'Export CSV des runs\n\nPour le tableur.' },
      }],
    ]);
    expect(outcome).toEqual({ kind: 'started', runId: 'run-9' });
    const beforeRead = seen.filter((s) => s.reads === 1).map((s) => cardOf(s.view, idea.id));
    expect(beforeRead).toContainEqual(expect.objectContaining({ column: 'design', lastRun: { kind: 'launched', id: 'run-9' } }));
    expect(gateway.reads).toBe(2);
    subscription.unsubscribe();
  });

  it('sends openspec-tdd/flow-accept with the change only', async () => {
    const { gateway, board } = setup();
    const drafted = item('Export', { change: 'export-csv', progress: progress({ draftingBranch: true }) });
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'accept');

    expect(gateway.started).toEqual([['Export', { project: 'susan', workflow: 'openspec-tdd/flow-accept', inputs: { change: 'export-csv' } }]]);
  });

  it('sends openspec-tdd/flow-sync with the change only', async () => {
    const { gateway, board } = setup();
    const delivered = item('Export', { status: 'done', change: 'export-csv', progress: progress({ accepted: 'main', tasks: { done: 3, total: 3 } }) });
    gateway.items = [delivered];
    await board.refresh();

    await board.launch(delivered, 'sync');

    expect(gateway.started).toEqual([['Export', { project: 'susan', workflow: 'openspec-tdd/flow-sync', inputs: { change: 'export-csv' } }]]);
  });

  it('sends openspec-tdd/flow-review with the change only (Review launched)', async () => {
    const { gateway, board } = setup();
    const drafted = item('Export', { change: 'export-csv', progress: progress({ draftingBranch: true }) });
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'review');

    expect(gateway.started).toEqual([['Export', { project: 'susan', workflow: 'openspec-tdd/flow-review', inputs: { change: 'export-csv' } }]]);
  });

  it('sends openspec-tdd/flow-update with the request without its surrounding spaces', async () => {
    const { gateway, board } = setup();
    const drafted = item('Export', { change: 'export-csv', progress: progress({ draftingBranch: true }) });
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'revise', '  Préciser le format  ');

    expect(gateway.started).toEqual([
      ['Export', { project: 'susan', workflow: 'openspec-tdd/flow-update', inputs: { change: 'export-csv', request: 'Préciser le format' } }],
    ]);
  });

  const reviewed = (status: string, blocking: number): KanbanItem =>
    item('Export', { change: 'export-csv', progress: progress({ draftingBranch: true, review: { status, blocking, nonBlocking: 2, nitpick: 3 } }) });

  it('sends openspec-tdd/flow-resolve with the blocking findings and no fixes on an empty text, when the review reads revise with a Blocker (Blockers to resolve)', async () => {
    const { gateway, board } = setup();
    const drafted = reviewed('revise', 1);
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'revise', '');

    expect(gateway.started).toEqual([
      ['Export', { project: 'susan', workflow: 'openspec-tdd/flow-resolve', inputs: { change: 'export-csv', findings: 'blocking' } }],
    ]);
  });

  it('sends openspec-tdd/flow-resolve with the trimmed text as fixes, when the review reads revise with a Blocker', async () => {
    const { gateway, board } = setup();
    const drafted = reviewed('revise', 1);
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'revise', '  Préciser le format CSV  ');

    expect(gateway.started).toEqual([
      ['Export', {
        project: 'susan',
        workflow: 'openspec-tdd/flow-resolve',
        inputs: { change: 'export-csv', findings: 'blocking', fixes: 'Préciser le format CSV' },
      }],
    ]);
  });

  it('sends openspec-tdd/flow-update with the request when the review reads accepted with a Blocker (Review accepted despite its Blockers)', async () => {
    const { gateway, board } = setup();
    const drafted = reviewed('accepted', 1);
    gateway.items = [drafted];
    await board.refresh();

    await board.launch(drafted, 'revise', 'Préciser le format CSV');

    expect(gateway.started).toEqual([
      ['Export', { project: 'susan', workflow: 'openspec-tdd/flow-update', inputs: { change: 'export-csv', request: 'Préciser le format CSV' } }],
    ]);
  });

  it('moves a ready card to in-progress at once when apply is launched', async () => {
    const { gateway, board } = setup();
    const ready = item('Export', { change: 'export-csv', status: 'ready' });
    gateway.items = [ready];
    await board.refresh();
    expect(titlesIn(board, 'ready')).toEqual(['Export']);

    const outcome = await board.launch(ready, 'apply');

    expect(gateway.started).toEqual([['Export', { project: 'susan', workflow: 'openspec-tdd/flow-apply', inputs: { change: 'export-csv' } }]]);
    expect(outcome).toEqual({ kind: 'started', runId: 'run-9' });
    expect(titlesIn(board, 'ready')).toEqual([]);
    expect(cardOf(board.current, 'Export')).toMatchObject({ column: 'in-progress', lastRun: { kind: 'launched', id: 'run-9' } });
  });

  it('shows the card in the column of the server once the launch grace has passed and the runs do not list its run', async () => {
    const { gateway, board, clock } = setup();
    const ready = item('Export', { status: 'ready' });
    gateway.items = [ready];
    await board.refresh();
    await board.launch(ready, 'apply');
    expect(cardOf(board.current, 'Export')?.column).toBe('in-progress');

    clock.at = new Date(clock.at.getTime() + LAUNCH_GRACE_MS);
    await board.refresh();

    expect(cardOf(board.current, 'Export')).toMatchObject({ column: 'ready', lastRun: { kind: 'not-found', id: 'run-9' } });
  });

  it('gives not-started with the refusal of the operator and keeps the card in its column', async () => {
    const { gateway, board } = setup();
    const idea = item('Export');
    gateway.items = [idea];
    await board.refresh();
    const refusal = { title: 'Identifiants manquants', hint: 'Créez le fichier.' };
    gateway.startError = new GatewayRejectedError(502, 'run_not_started', refusal);

    expect(await board.launch(idea, 'draft')).toEqual({ kind: 'not-started', refusal });
    expect(titlesIn(board, 'idea')).toEqual(['Export']);
    expect(cardOf(board.current, 'Export')?.lastRun).toEqual({ kind: 'none' });
  });

  it.each([
    [503, 'budget_unreadable'],
    [409, 'budget_exhausted'],
  ])('gives not-started with the refusal of the operator on a %i %s', async (status, code) => {
    const { gateway, board } = setup();
    const idea = item('Export');
    gateway.items = [idea];
    await board.refresh();
    const refusal = { title: 'La dépense du projet « susan-dev » ne peut pas être lue', hint: 'Retirez ce plafond sur la page Budget du projet.' };
    gateway.startError = new GatewayRejectedError(status, code, refusal);

    expect(await board.launch(idea, 'draft')).toEqual({ kind: 'not-started', refusal });
  });

  it('gives run-active on a 409 run_active, keeps the card in its column and reads the items again', async () => {
    const { gateway, board } = setup();
    const ready = item('Export', { status: 'ready' });
    gateway.items = [ready];
    await board.refresh();
    gateway.startError = new GatewayRejectedError(409, 'run_active');

    expect(await board.launch(ready, 'apply')).toEqual({ kind: 'run-active' });
    expect(gateway.reads).toBe(2);
    expect(titlesIn(board, 'ready')).toEqual(['Export']);
  });

  it('posts the merge route of the item instead of a run start, and shows the merge run as pending before the next read (Acceptance to merge)', async () => {
    const { gateway, board } = setup();
    const accepted = item('Export', { change: 'export-csv', progress: progress({ draftingBranch: true, accepted: 'branch' }) });
    gateway.items = [accepted];
    await board.refresh();
    const seen: { reads: number; view: View<import('./board').BoardView> }[] = [];
    const subscription = board.state$().subscribe((view) => seen.push({ reads: gateway.reads, view }));

    const outcome = await board.launch(accepted, 'merge');

    expect(gateway.merged).toEqual(['Export']);
    expect(gateway.started).toEqual([]);
    expect(outcome).toEqual({ kind: 'started', runId: 'run-9' });
    const beforeRead = seen.filter((s) => s.reads === 1).map((s) => cardOf(s.view, accepted.id));
    expect(beforeRead).toContainEqual(expect.objectContaining({ column: 'design', lastRun: { kind: 'launched', id: 'run-9' } }));
    subscription.unsubscribe();
  });

  it('gives nothing-to-merge on a 409 nothing_to_merge, starts no run and keeps the card in its column (Nothing to merge)', async () => {
    const { gateway, board } = setup();
    const applied = item('Export', { status: 'in-progress', progress: progress({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export' }) });
    gateway.items = [applied];
    await board.refresh();
    gateway.mergeError = new GatewayRejectedError(409, 'nothing_to_merge');

    expect(await board.launch(applied, 'merge')).toEqual({ kind: 'failed', reason: 'nothing-to-merge' });
    expect(gateway.started).toEqual([]);
    expect(cardOf(board.current, 'Export')).toMatchObject({ column: 'in-progress', lastRun: { kind: 'none' } });
  });

  /** The 409 of a branch that changes the tooling paths, as the gateway raises it. */
  const toolingRejection = () => new GatewayRejectedError(409, 'tooling_changed', null, { paths: ['.awf/workflows/merge-change.yaml'] });

  it('gives tooling-changed with the paths on a 409 tooling_changed, starts no run and keeps the card in its column (Tooling paths changed)', async () => {
    const { gateway, board } = setup();
    const applied = item('Export', { gated: true, status: 'in-progress', progress: progress({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }) });
    gateway.items = [applied];
    await board.refresh();
    gateway.mergeError = toolingRejection();

    expect(await board.launch(applied, 'merge')).toEqual({ kind: 'failed', reason: 'tooling-changed', paths: ['.awf/workflows/merge-change.yaml'] });
    expect(gateway.started).toEqual([]);
    expect(cardOf(board.current, 'Export')).toMatchObject({ column: 'in-progress', lastRun: { kind: 'none' } });
  });

  it('gives not-an-acceptor on a 403 not_an_acceptor and starts no run (Merge posted by a non-acceptor)', async () => {
    const { gateway, board } = setup();
    const draft = item('Export', { gated: true, progress: progress({ draftingBranch: true }) });
    gateway.items = [draft];
    await board.refresh();
    gateway.mergeError = new GatewayRejectedError(403, 'not_an_acceptor');

    expect(await board.launch(draft, 'merge')).toEqual({ kind: 'failed', reason: 'not-an-acceptor' });
    expect(gateway.started).toEqual([]);
    expect(cardOf(board.current, 'Export')).toMatchObject({ column: 'design', lastRun: { kind: 'none' } });
  });

  it('gives the failure of another rejection', async () => {
    const { gateway, board } = setup();
    const idea = item('Export');
    gateway.startError = new GatewayRejectedError(403, 'cross_site_request');
    expect(await board.launch(idea, 'draft')).toEqual({ kind: 'failed', reason: 'cross-site' });
  });
});

describe('ChangeBoard and the gate of a card', () => {
  const at = new Date('2026-12-16T10:00:00Z');
  const merge = (outcome: LastMerge['outcome']): LastMerge =>
    ({ run: 'run-m', branch: 'change/export-csv', outcome, forgeStatus: null, commit: 'm1', after: null }) as LastMerge;
  const applied = (id: string, outcome: LastMerge['outcome'], over: Partial<KanbanItem> = {}) =>
    item(id, {
      gated: true, status: 'in-review', runs: ['run-m'], lastMerge: merge(outcome),
      progress: progress({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv' }), ...over,
    });
  const requested: GateEvent = { type: 'verification_requested', at, run: 'run-m', author: 'alice' } as GateEvent;
  const refused: GateEvent = { type: 'verification_refused', at, code: 'tooling_changed', paths: ['.awf/workflows/merge-change.yaml'] } as GateEvent;
  const failed: GateEvent = { type: 'verification_failed', at, run: 'run-m', cause: 'branch_head' } as GateEvent;

  it('reads the gate of a gated card whose last merge is main_moved with no active run, and gives its last event (New verification stopped on the tooling paths)', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [applied('Export', 'main_moved')];
    runs.statuses.set('run-m', 'completed');
    gateway.gates.set('Export', { gated: true, events: [requested, refused] });

    await board.refresh();

    expect(gateway.gateReads).toContain('Export');
    expect(cardOf(board.current, 'Export')).toMatchObject({ lastGateEvent: refused });
  });

  it('reads the gate of a gated card whose last merge is run_failed, and gives its last event (Branch moved after the verification)', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [applied('Export', 'run_failed')];
    runs.statuses.set('run-m', 'failed');
    gateway.gates.set('Export', { gated: true, events: [requested, failed] });

    await board.refresh();

    expect(cardOf(board.current, 'Export')).toMatchObject({ lastGateEvent: failed });
  });

  it('reads no gate for a card that is not gated, whose last merge is not main_moved nor run_failed, or whose run is active', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [
      applied('Plain', 'main_moved', { gated: false, runs: ['run-p'] }),
      applied('Conflict', 'conflict', { runs: ['run-c'] }),
      applied('Running', 'main_moved', { runs: ['run-r'] }),
    ];
    runs.statuses.set('run-p', 'completed');
    runs.statuses.set('run-c', 'failed');
    runs.statuses.set('run-r', 'running');

    await board.refresh();

    expect(gateway.gateReads).toEqual([]);
    expect(cardOf(board.current, 'Plain')).toMatchObject({ lastGateEvent: null });
  });

  it('gives the gate events of a card when its history opens (Forge refusal in the history)', async () => {
    const { gateway, board } = setup();
    const forge: GateEvent = { type: 'forge_refused', at, commit: 'm1', status: 405 } as GateEvent;
    gateway.gates.set('Export', { gated: true, events: [requested, forge] });

    expect(await board.gateHistory('Export')).toEqual({ kind: 'read', gate: { gated: true, events: [requested, forge] } });
    expect(gateway.gateReads).toEqual(['Export']);
  });
});

describe('ChangeBoard.refresh after an incomplete read', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('reads again while a run is not found or a progress is unavailable, then stops once the board is complete', async () => {
    const { gateway, runs, board } = setup();
    gateway.items = [item('Audit', { status: 'in-progress', runs: ['run-1'], progress: { known: false, reason: 'forge-unavailable' } })];

    await board.refresh();
    expect(gateway.reads).toBe(1);
    await vi.advanceTimersByTimeAsync(M.BOARD_RETRY_MS);
    expect(gateway.reads).toBe(2);

    runs.statuses.set('run-1', 'completed');
    gateway.items = [item('Audit', { status: 'in-progress', runs: ['run-1'] })];
    await vi.advanceTimersByTimeAsync(M.BOARD_RETRY_MS);
    expect(gateway.reads).toBe(3);
    await vi.advanceTimersByTimeAsync(10 * M.BOARD_RETRY_MS);
    expect(gateway.reads).toBe(3);
  });

  it('stops after BOARD_RETRIES reads when the board stays incomplete', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit', { status: 'in-progress', runs: ['run-gone'] })];

    await board.refresh();
    await vi.advanceTimersByTimeAsync(20 * M.BOARD_RETRY_MS);

    expect(gateway.reads).toBe(1 + M.BOARD_RETRIES);
  });
});

describe('ChangeBoard.follow', () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it('reads the items once for three feed events within the debounce', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit')];
    const changes = new Subject<BacklogEvent>();
    const subscription = board.follow({ changes: () => changes }, { visible$: new BehaviorSubject(false) });

    changes.next({ type: 'item' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS / 5);
    changes.next({ type: 'run', runId: 'run-1' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS / 5);
    changes.next({ type: 'item' });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);

    expect(gateway.reads).toBe(1);
    expect(titlesIn(board, 'idea')).toEqual(['Audit']);
    subscription.unsubscribe();
  });

  it('reads at 0 s, 60 s and 120 s while the page is visible and no event comes', async () => {
    const { gateway, board } = setup();
    const subscription = board.follow(noFeed, { visible$: new BehaviorSubject(true) });

    expect(M.BOARD_POLL_MS).toBe(60_000);
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);
    expect(gateway.reads).toBe(1);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(gateway.reads).toBe(2);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(gateway.reads).toBe(3);
    subscription.unsubscribe();
  });

  it('does not read while the page is hidden for 5 minutes, then reads once when it becomes visible', async () => {
    const { gateway, board } = setup();
    const visible$ = new BehaviorSubject(false);
    const subscription = board.follow(noFeed, { visible$ });

    await vi.advanceTimersByTimeAsync(5 * 60_000);
    expect(gateway.reads).toBe(0);

    visible$.next(true);
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);
    expect(gateway.reads).toBe(1);
    subscription.unsubscribe();
  });

  const runningSetup = async () => {
    const s = setup();
    s.gateway.items = [item('Apply', { status: 'ready', runs: ['run-1'] }), item('Other', { status: 'ready', runs: ['run-2'] })];
    s.runs.statuses.set('run-1', 'running');
    s.runs.statuses.set('run-2', 'running');
    const at = new Date('2026-11-24T09:50:00Z');
    s.progresses.set('run-1', { workflow: 'openspec-tdd/flow-apply', currentStep: 'plan', stepsDone: 1, stepsTotal: 4, startedAt: at });
    s.progresses.set('run-2', { workflow: 'openspec-tdd/flow-apply', currentStep: 'plan', stepsDone: 1, stepsTotal: 4, startedAt: at });
    const changes = new Subject<BacklogEvent>();
    await s.board.refresh();
    const reads = s.gateway.reads;
    const subscription = s.board.follow({ changes: () => changes }, { visible$: new BehaviorSubject(false) });
    return { ...s, changes, reads, subscription };
  };

  it('applies a step event to the card of its run at once, and leaves the other cards as they are', async () => {
    const { board, changes, subscription } = await runningSetup();

    changes.next({ type: 'step', runId: 'run-1', step: 'plan', status: 'completed' });
    changes.next({ type: 'step', runId: 'run-1', step: 'test', status: 'running' });

    expect(cardOf(board.current, 'Apply')?.runProgress).toMatchObject({ currentStep: 'test', stepsDone: 2, stepsTotal: 4 });
    expect(cardOf(board.current, 'Other')?.runProgress).toMatchObject({ currentStep: 'plan', stepsDone: 1 });
    subscription.unsubscribe();
  });

  it('reads the board at most once per 5 s for a burst of step events', async () => {
    const { gateway, changes, reads, subscription } = await runningSetup();

    expect(M.STEP_READ_MS).toBe(5_000);
    for (let k = 0; k < 10; k++) {
      changes.next({ type: 'step', runId: 'run-1', step: `s${k}`, status: 'running' });
      await vi.advanceTimersByTimeAsync(400);
    }
    expect(gateway.reads - reads).toBe(1);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(gateway.reads - reads).toBe(2);
    await vi.advanceTimersByTimeAsync(20_000);
    expect(gateway.reads - reads).toBe(2);
    subscription.unsubscribe();
  });

  it('moves a card from « Acceptation à fusionner » to « Accepté » at the read of 60 s, after a merge made by hand, without a feed event', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Export', { progress: progress({ draftingBranch: true, accepted: 'branch' }) })];
    const subscription = board.follow(noFeed, { visible$: new BehaviorSubject(true) });
    await vi.advanceTimersByTimeAsync(REFRESH_DEBOUNCE_MS);
    const before = cardOf(board.current, 'Export');
    expect(before?.column).toBe('design');
    expect(before && designStageOf(before.item.progress as ChangeProgress)).toBe('accepted-on-branch');

    gateway.items = [item('Export', { progress: progress({ accepted: 'main' }) })];
    await vi.advanceTimersByTimeAsync(60_000);

    const after = cardOf(board.current, 'Export');
    expect(after?.column).toBe('design');
    expect(after && designStageOf(after.item.progress as ChangeProgress)).toBe('accepted');
    subscription.unsubscribe();
  });
});

describe('ChangeBoard.estimate', () => {
  const known = { runs: 3, median: { totalMicros: 500_000, tokens: 182_000 } };

  it('reads the gateway once for two calls with the same project and workflow (One read per workflow)', async () => {
    const { estimates, board } = setup();
    estimates.answer = known;
    expect(await board.estimate('susan', 'openspec-tdd/flow-apply')).toEqual(known);
    expect(await board.estimate('susan', 'openspec-tdd/flow-apply')).toEqual(known);
    expect(estimates.calls).toEqual([['susan', 'openspec-tdd/flow-apply']]);
  });

  it('returns null on a failed read and reads it again at the next call (Estimate unavailable)', async () => {
    const { estimates, board } = setup();
    estimates.answer = new GatewayUnreachableError();
    expect(await board.estimate('susan', 'openspec-tdd/flow-apply')).toBeNull();
    estimates.answer = known;
    expect(await board.estimate('susan', 'openspec-tdd/flow-apply')).toEqual(known);
    expect(estimates.calls).toHaveLength(2);
  });
});

describe('ChangeBoard.assignProject and close', () => {
  it('gives a project to an item without one, then a closed item leaves the board', async () => {
    const { gateway, board } = setup();
    gateway.items = [item('Audit', { project: null })];
    await board.refresh();

    expect(await board.assignProject('Audit', 'susan')).toEqual({ kind: 'done' });
    expect(gateway.items[0]?.project).toBe('susan');
    expect(await board.close('Audit', '')).toEqual({ kind: 'done' });
    expect(gateway.closed).toEqual([['Audit', '']]);
    expect([...columnsOf(board.current).values()].flat()).toEqual([]);
  });

  it('gives the failure of the Problem code', async () => {
    const { gateway, board } = setup();
    gateway.editError = new GatewayRejectedError(409, 'item_closed');
    expect(await board.close('Audit', '')).toEqual({ kind: 'failed', reason: 'item-closed' });
  });
});

describe('ChangeBoard.setPriority, setMilestone and milestones', () => {
  const v1 = { id: 7, title: 'v1', dueOn: null, state: 'open' as const, late: false };

  it('shows the new priority at once, sends it, then reads the board again', async () => {
    const { gateway, board, kanban } = setup();
    gateway.items = [item('Audit', { priority: 'P2' })];
    await board.refresh();
    const answer = new Subject<void>();
    kanban.pendingWrite = answer;
    const reads = kanban.calls.length;

    const done = board.setPriority('Audit', 'P0');
    expect(cardOf(board.current, 'Audit')!.item.priority).toBe('P0');
    answer.next();
    await expect(done).resolves.toEqual({ kind: 'done' });
    expect(kanban.writes).toEqual([{ id: 'Audit', priority: 'P0' }]);
    expect(kanban.calls.length).toBe(reads + 1);
    expect(cardOf(board.current, 'Audit')!.item.priority).toBe('P0');
  });

  it('puts the priority back and gives the failure when the server does not answer', async () => {
    const { gateway, board, kanban } = setup();
    gateway.items = [item('Audit', { priority: 'P2' })];
    await board.refresh();
    kanban.writeError = new GatewayUnreachableError();

    await expect(board.setPriority('Audit', 'P0')).resolves.toEqual({ kind: 'failed', reason: 'unreachable' });
    expect(cardOf(board.current, 'Audit')!.item.priority).toBe('P2');
  });

  it('attaches the card to a milestone, detaches it with null, and gives milestone-unknown on a 422', async () => {
    const { gateway, board, kanban } = setup();
    gateway.items = [item('Audit', { repository: 'acme/web' })];
    await board.refresh();

    await expect(board.setMilestone('Audit', v1)).resolves.toEqual({ kind: 'done' });
    expect(cardOf(board.current, 'Audit')!.item.milestone).toMatchObject({ id: 7 });
    await board.setMilestone('Audit', null);
    expect(kanban.writes).toEqual([{ id: 'Audit', milestone: 7 }, { id: 'Audit', milestone: null }]);
    expect(cardOf(board.current, 'Audit')!.item.milestone).toBeNull();

    kanban.writeError = new GatewayRejectedError(422, 'milestone_unknown');
    await expect(board.setMilestone('Audit', v1)).resolves.toEqual({ kind: 'failed', reason: 'milestone-unknown' });
    expect(cardOf(board.current, 'Audit')!.item.milestone).toBeNull();
  });

  it('reads the milestones of the repository again after a 422 milestone_unknown', async () => {
    const { gateway, board, kanban } = setup();
    gateway.items = [item('Audit', { repository: 'acme/web' })];
    kanban.milestoneLists.set('acme/web', { milestones: [v1], state: 'fresh' });
    await board.refresh();
    await board.milestones('acme/web');
    kanban.writeError = new GatewayRejectedError(422, 'milestone_unknown');

    await board.setMilestone('Audit', v1);
    await board.milestones('acme/web');

    expect(kanban.milestoneReads).toEqual(['acme/web', 'acme/web']);
  });

  it('reads the milestones of a repository once, and again after a failed read', async () => {
    const { board, kanban } = setup();
    kanban.milestoneLists.set('acme/web', new GatewayUnreachableError());
    await expect(board.milestones('acme/web')).resolves.toBeNull();
    kanban.milestoneLists.set('acme/web', { milestones: [v1], state: 'fresh' });
    await expect(board.milestones('acme/web')).resolves.toEqual({ milestones: [v1], state: 'fresh' });
    await board.milestones('acme/web');
    expect(kanban.milestoneReads).toEqual(['acme/web', 'acme/web']);
  });
});
