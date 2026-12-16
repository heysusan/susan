// @vitest-environment jsdom
// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The helper `plain` below is written with escapes; the expected strings use plain spaces.
import { BehaviorSubject, NEVER, of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { BacklogEvent, BacklogGateway, DraftSpec, Idea } from '../application/backlog';
import type { BudgetGateway } from '../application/budget';
import { ChangeBoard, type Estimate, type PageVisibility } from '../application/board';
import type { CostsGateway } from '../application/costs';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from '../application/errors';
import type { Clock, RunList, RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { FollowRun, ShowRuns } from '../application/usecases';
import type { BacklogItem, Gate, GateEvent, LastMerge } from '../domain/backlog';
import type { KanbanItem, Milestone, RunCause, RunProgress, SavedView } from '../domain/kanban';
import { InMemoryKanban } from '../application/in-memory-kanban';
import type { BudgetEntry, BudgetReading, CapReading } from '../domain/budget';
import { cardOffers, COLUMNS, type ChangeProgress, type Column, type DisabledReason } from '../domain/board';
import type { Run, RunStatus } from '../domain/run';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { NO_LOCAL_WRITES, UNTYPED_NAME } from './backlog-messages';
import { advancePending, NOT_AN_ACCEPTOR, toolingChanged, CORRECTIONS_REQUIRED, disabledReason, EMPTY_COLUMN, launchNotStarted, mergeCause, milestonesUnread, NO_ESTIMATE, NOTHING_TO_MERGE, NO_REPOSITORY_MILESTONES, planFailure, PREPARING_PROJECT, progressReason, RUN_ACTIVE, stageLine } from './board-messages';
import { STYLE } from './board-page-style';
import { configureBudget } from './budget-services';
import { configureCosts } from './costs-services';
import { ACTION, ACTION_ICON, COLUMN } from './labels';
import { configureRequests } from './requests-services';
import { configure } from './services';
import { configureRepositories } from './repositories-services';
import { RepositoryCatalog } from '../application/repositories';
import { RepositoryPreparation } from '../application/repository-preparation';
import type { Readiness } from '../domain/readiness';
import { configurePreparation } from './preparation-services';
import './index';

/** An icon constant as the DOM serialises it once parsed. */
const parsed = (svg: string): string => {
  const box = document.createElement('span');
  box.innerHTML = svg;
  return box.innerHTML;
};

/** The control starts with a decorative icon, then a label that names it. */
const expectIconFirst = (el: Element): void => {
  const [icon, label] = [...el.children];
  expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]'), el.textContent!).toBe(true);
  expect(icon?.querySelector('svg'), el.textContent!).not.toBeNull();
  expect(label?.textContent?.trim(), el.textContent!).not.toBe('');
};

// Loaded per test, so that a missing module fails each test instead of the whole file.
let S: typeof import('./board-services');
const SERVICES = './board-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./board-services');
});

const DRAFTING_URL = 'https://git.example/heysusan/susan/src/branch/docs/propose-export-csv';
const CHANGE_URL = 'https://git.example/heysusan/susan/src/branch/change/export-csv';

const known = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}): ChangeProgress => ({
  known: true, draftingBranch: false, accepted: 'none', archived: 'none', tasks: null, draftingBranchUrl: null, changeBranch: null, changeBranchUrl: null, review: null, ...over,
});

const item = (id: string, over: Partial<KanbanItem> = {}): KanbanItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'susan', change: id.toLowerCase().replace(/ /g, '-'),
  status: 'backlog', blocked: false, runs: [], progress: known(), repository: null, client: null, milestone: null, buildBranch: null, ...over,
});

const run = (id: string, status: RunStatus): Run => ({
  id, workflow: 'openspec-tdd/flow-propose', project: 'susan', workflowReadable: false, status,
  startedAt: new Date('2026-11-24T10:00:00Z'), finishedAt: null, steps: [],
});

class InMemoryBacklog implements BacklogGateway {
  items: BacklogItem[] = [];
  reads = 0;
  /** When true, every read after the first never answers: what the page shows comes from the launch alone. */
  hold = false;
  startError: Error | null = null;
  started: [string, DraftSpec][] = [];
  confirmed: string[] = [];
  nextRun = 'run-9';
  /** When set, a start answers only when the test emits on it: the start stays pending meanwhile. */
  pendingStart: Subject<string> | null = null;

  list = (): Observable<readonly BacklogItem[]> => {
    this.reads++;
    return this.hold && this.reads > 1 ? NEVER : of([...this.items]);
  };

  create = (idea: Idea): Observable<BacklogItem> => of(item(idea.title));

  confirm = (id: string): Observable<BacklogItem> => {
    this.confirmed.push(id);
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
    if (this.pendingStart !== null) {
      return this.pendingStart;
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

class InMemoryRuns implements RunsGateway {
  statuses = new Map<string, RunStatus>();
  list = (): Observable<RunList> => of({ runs: [], total: 0 });
  source = (): Observable<never> => NEVER;
  get = (id: string): Observable<Run> => {
    const status = this.statuses.get(id);
    return status === undefined ? throwError(() => new RunNotFoundError(id)) : of(run(id, status));
  };
}

class InMemoryEstimates {
  calls: [string, string][] = [];
  answer: Estimate = { runs: 0, median: null };
  estimate = (project: string, workflow: string): Observable<Estimate> => {
    this.calls.push([project, workflow]);
    return of(this.answer);
  };
}

class InMemoryViews {
  views: SavedView[] = [];
  blocked = false;
  load = (): readonly SavedView[] => this.views;
  save = (views: readonly SavedView[]): boolean => {
    if (this.blocked) return false;
    this.views = [...views];
    return true;
  };
}

class FakeClock implements Clock {
  at = new Date('2026-11-25T10:00:00Z');
  now = (): Date => this.at;
}

const unset: CapReading = { spent: 0, cap: null, remaining: 0, share: 0, state: 'unset' };
const reading = (project: string, euros: CapReading): BudgetReading => ({
  project, monthEnd: '2026-12-31T23:59:59Z', tokens: unset, euros, cancelledRuns: [], history: [],
});
/** `acme` at 52 € of a cap of 50 €. */
const acmeOver: BudgetEntry = { project: 'acme', reading: reading('acme', { spent: 52_000_000, cap: 50_000_000, remaining: 0, share: 104, state: 'exhausted' }) };
/** `beta` at 10 € of a cap of 50 €. */
const betaOk: BudgetEntry = { project: 'beta', reading: reading('beta', { spent: 10_000_000, cap: 50_000_000, remaining: 40_000_000, share: 20, state: 'ok' }) };
const acmeUnreadable: BudgetEntry = {
  project: 'acme',
  error: {
    code: 'budget_unreadable',
    title: 'La dépense du projet « acme » ne peut pas être lue',
    hint: "Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible ; les exécutions en cours continuent. Réessayez dans une minute ; si l'erreur persiste, vérifiez le stockage de la consommation de l'opérateur.",
  },
};

class InMemoryBudgets implements BudgetGateway {
  entries: BudgetEntry[] = [];
  list = (): Observable<readonly BudgetEntry[]> => of([...this.entries]);
  get = (): Observable<BudgetReading> => NEVER;
  setCaps = (): Observable<BudgetReading> => NEVER;
}

const noCosts: CostsGateway = { run: () => NEVER, item: () => NEVER, month: () => NEVER };

// jsdom does no layout: it has no scrollIntoView
Element.prototype.scrollIntoView = () => undefined;
// jsdom has no matchMedia, which the shell reads for its drawer: no query matches
window.matchMedia = (query: string) =>
  ({ matches: false, media: query, onchange: null, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList;

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};
const afterDebounce = async () => {
  await new Promise((r) => setTimeout(r, 120));
  await settle();
};

/** EventSource double of the realtime connection that the shell reads. */
class FakeEventSource implements EventSourceLike {
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(readonly url: string) {}
  addEventListener(): void {}
  close(): void {}
}

let gateway: InMemoryBacklog;
let runs: InMemoryRuns;
let causes: Map<string, RunCause>;
let progresses: Map<string, RunProgress>;
let estimates: InMemoryEstimates;
let budgets: InMemoryBudgets;
let clock: FakeClock;
let board: ChangeBoard;
let kanban: InMemoryKanban;
let views: InMemoryViews;
let feed: Subject<BacklogEvent>;
let backlogFeed: { changes: () => Observable<BacklogEvent> };
let visible: BehaviorSubject<boolean>;
let visibility: PageVisibility;
let root: ShadowRoot;

/** Doubles of every service that the shell and the page read: runs, sources, realtime connection, requests, costs, board. */
function configureDoubles(setup: () => void): void {
  const shellRuns: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  clock = new FakeClock();
  configure({
    showRuns: new ShowRuns(shellRuns, runFeed, runRequests), followRun: new FollowRun(shellRuns, runFeed, runRequests),
    clock: { now: () => clock.now() }, realtime: connection,
  });
  configureRequests(new RequestsBoard({ listOpen: () => of([]), answer: () => NEVER, resume: () => NEVER }), { changes: () => NEVER });
  configureCosts(noCosts, clock);
  budgets = new InMemoryBudgets();
  configureBudget(budgets);
  gateway = new InMemoryBacklog();
  runs = new InMemoryRuns();
  causes = new Map();
  progresses = new Map();
  estimates = new InMemoryEstimates();
  kanban = new InMemoryKanban(gateway.list, (id) => runs.statuses.get(id) ?? null, (id) => causes.get(id) ?? null, (id) => progresses.get(id) ?? null);
  setup();
  configureRepositories(new RepositoryCatalog({
    all: () => of([
      { fullName: 'acme/api', owner: 'acme', name: 'api', private: false, archived: false, mirror: false, empty: false, project: null },
      { fullName: 'acme/web', owner: 'acme', name: 'web', private: false, archived: false, mirror: false, empty: false, project: 'prj-7k3q9x2m' },
    ]),
  }));
  views = new InMemoryViews();
  board = new ChangeBoard(gateway, kanban, estimates, clock);
  vi.spyOn(board, 'follow');
  feed = new Subject<BacklogEvent>();
  backlogFeed = { changes: () => feed };
  // Hidden by default, so that the poll of a visible page adds no read to the counts of the tests.
  visible = new BehaviorSubject<boolean>(false);
  visibility = { visible$: visible };
  S.configureBoard(board, backlogFeed, visibility, views);
}

/** Mounts the page in its shell, as `board.html` does, with the attributes of `<html>` that the server writes. */
async function mount(setup: () => void = () => undefined, html: { localWrites?: string; query?: string; client?: string; forge?: string } = {}): Promise<void> {
  window.history.replaceState(null, '', `${html.client === undefined ? '/board' : '/client'}${html.query ?? ''}`);
  document.documentElement.dataset['localWrites'] = html.localWrites ?? 'true';
  document.documentElement.dataset['forgeUrl'] = html.forge ?? '';
  configureDoubles(setup);
  const board = html.client === undefined ? '<nexus-board-page></nexus-board-page>' : `<nexus-board-page client="${html.client}"></nexus-board-page>`;
  document.body.innerHTML = `<nexus-shell current="board"><main id="contenu" tabindex="-1">${board}</main></nexus-shell>`;
  const page = document.body.querySelector('nexus-board-page')!;
  expect(page.shadowRoot, 'the shadow root of <nexus-board-page>').not.toBeNull();
  root = page.shadowRoot!;
  await afterDebounce();
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
  delete document.documentElement.dataset['forgeUrl'];
  window.history.replaceState(null, '', '/');
  vi.restoreAllMocks();
});

const text = (node: Node | null | undefined): string => (node?.textContent ?? '').replace(/\s+/g, ' ').trim();
/** Text without the variation selector U+FE0E that some glyphs carry. */
const bare = (s: string): string => s.replace(/\uFE0E/g, '');
/** Text with U+202F and U+00A0 (written by Intl) and runs of spaces turned into one space. */
const plain = (s: string | null | undefined): string => (s ?? '').replace(/[\u202F\u00A0]/g, ' ').replace(/\s+/g, ' ').trim();

const PAGE = { localWrites: true };
const LAUNCHING = (['draft', 'review', 'accept', 'revise', 'apply', 'sync', 'archive'] as const).map((a) => ACTION[a]);

/** The heading of a section: its first heading element. */
const headingOf = (section: Element): HTMLElement | null => section.querySelector<HTMLElement>('h1, h2, h3, h4, h5, h6');
/** The column sections, in the order of the page. */
const sections = (): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('section.column')].filter((s) => headingOf(s) !== null);
const column = (c: Column): HTMLElement => {
  const found = sections().find((s) => bare(text(headingOf(s))).includes(COLUMN[c].label));
  expect(found, `the column « ${COLUMN[c].label} »`).toBeDefined();
  return found!;
};
/** The cards: an `article` that holds an item title. */
const cards = (): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('article')];
const card = (title: string, scope: ParentNode = root): HTMLElement => {
  const found = [...scope.querySelectorAll<HTMLElement>('article')].find((a) => text(a).includes(title));
  expect(found, `the card of « ${title} »`).toBeDefined();
  return found!;
};
const columnOfCard = (title: string): Column | undefined =>
  COLUMNS.find((c) => [...column(c).querySelectorAll('article')].some((a) => text(a).includes(title)));

/** The discussion panel of the board, in the page or in the shadow root of one of its elements. */
const panel = (): HTMLElement => {
  const found = root.querySelector<HTMLElement>('[role="dialog"]')
    ?? [...root.querySelectorAll('*')].map((e) => e.shadowRoot?.querySelector<HTMLElement>('[role="dialog"]')).find((d) => d) ?? null;
  expect(found, 'the discussion panel ([role="dialog"])').not.toBeNull();
  return found!;
};

const buttonOf = (scope: ParentNode, label: string): HTMLButtonElement | undefined =>
  [...scope.querySelectorAll<HTMLButtonElement>('button')].find((b) => text(b) === label);
const offers = (scope: ParentNode, label: string): boolean => {
  const b = buttonOf(scope, label);
  return b !== undefined && !b.disabled;
};
const click = async (scope: ParentNode, label: string): Promise<void> => {
  const b = buttonOf(scope, label);
  expect(b, `the button « ${label} »`).toBeDefined();
  b!.click();
  await settle();
};

/** The text of `scope` outside the nodes hidden from assistive technologies. */
const visibleText = (scope: Element): string => {
  const clone = scope.cloneNode(true) as Element;
  clone.querySelectorAll('[aria-hidden="true"]').forEach((e) => e.remove());
  return text(clone);
};

/** The form field of `scope` whose visible label reads `name`. */
function field(scope: HTMLElement, name: string): HTMLInputElement | HTMLTextAreaElement {
  const label = [...scope.querySelectorAll<HTMLLabelElement>('label')].find((l) => text(l) === name || text(l).startsWith(`${name} `));
  expect(label, `the label « ${name} »`).toBeDefined();
  const control = label!.htmlFor ? (label!.getRootNode() as ShadowRoot).getElementById(label!.htmlFor) : label!.querySelector('input, textarea');
  expect(control, `the field of « ${name} »`).not.toBeNull();
  return control as HTMLInputElement | HTMLTextAreaElement;
}
const errorOf = (input: HTMLElement): string =>
  (input.getAttribute('aria-describedby') ?? '').split(/\s+/).filter(Boolean).map((id) => text((input.getRootNode() as ShadowRoot).getElementById(id))).join(' ');
const submit = async (scope: HTMLElement): Promise<void> => {
  const form = scope.querySelector('form') ?? [...scope.querySelectorAll('*')].map((e) => e.shadowRoot?.querySelector('form')).find((f) => f) ?? null;
  expect(form, 'the revision form of the discussion panel').not.toBeNull();
  form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
};

/** The text next to a disabled offer of `it`, as the page writes it. */
const reasonOf = (it: BacklogItem, reason: DisabledReason): string => {
  const offer = cardOffers(it, { kind: 'none' }, PAGE).find((o) => o.reason === reason);
  expect(offer, `an offer disabled with ${reason}`).toBeDefined();
  return disabledReason(reason, offer!, it);
};

describe('<nexus-board-page>', () => {
  it('shows the seven columns in order, each with its glyph, its label and its number of cards (Columns of the board)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit'), item('Badge'),
        item('Export CSV', { status: 'ready' }),
        item('Flux', { status: 'done', progress: known({ tasks: { done: 3, total: 3 } }) }),
      ];
    });
    const expected: Record<Column, number> = { idea: 2, design: 0, ready: 1, 'in-progress': 0, 'awaiting-answer': 0, 'in-review': 0, done: 1 };
    const found = sections();
    expect(found.map((s) => COLUMNS.find((c) => bare(text(headingOf(s))).includes(COLUMN[c].label)))).toEqual([...COLUMNS]);
    found.forEach((s, i) => {
      const c = COLUMNS[i]!;
      const heading = headingOf(s)!;
      expect(bare(text(heading))).toMatch(new RegExp(`${COLUMN[c].label}\\D*\\b${expected[c]}\\b`));
      const glyph = [...heading.querySelectorAll('[aria-hidden="true"]')].find((e) => bare(text(e)) === bare(COLUMN[c].glyph));
      expect(glyph, `the hidden glyph of « ${COLUMN[c].label} »`).toBeDefined();
      expect(s.querySelectorAll('article')).toHaveLength(expected[c]);
    });
  });

  it('says what brings a card into « Prêt » when it is empty (Empty column)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    expect(text(column('ready'))).toContain(EMPTY_COLUMN.ready);
  });

  it('shows « ⊘ Bloqué » on a blocked ready card in « Prêt » (Blocked item)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { status: 'ready', blocked: true })];
    });
    expect(text(card('Audit', column('ready')))).toContain('⊘ Bloqué');
  });

  it('holds each column label, « Bloqué » and the stage as text, beside any glyph (Status without colour)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { status: 'ready', blocked: true }),
        item('Export CSV', { progress: known({ draftingBranch: true, accepted: 'branch', draftingBranchUrl: DRAFTING_URL }) }),
      ];
    });
    COLUMNS.forEach((c) => expect(visibleText(headingOf(column(c))!)).toContain(COLUMN[c].label));
    expect(visibleText(card('Audit', column('ready')))).toContain('Bloqué');
    expect(visibleText(card('Export CSV', column('design')))).toContain('Acceptation à fusionner');
  });

  it('reads « Brouillon » and offers « Accepter » as primary, « Traiter les remarques », and « Faire relire » enabled and secondary (Offers before the acceptance)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) })];
    });
    const c = card('Export CSV', column('design'));
    expect(text(c)).toContain('Brouillon');
    expect(offers(c, 'Accepter')).toBe(true);
    expect(buttonOf(c, 'Accepter')!.classList.contains('pos-button')).toBe(true);
    expect(offers(c, 'Traiter les remarques')).toBe(true);
    expect(buttonOf(c, 'Traiter les remarques')!.classList.contains('pos-chip')).toBe(true);
    const review = buttonOf(c, 'Faire relire');
    expect(review, 'the button « Faire relire »').toBeDefined();
    expect(review!.disabled).toBe(false);
    expect(review!.classList.contains('pos-chip')).toBe(true);
  });

  it('sends flow-sync with the change when you click « Mettre à jour les spécifications » on a delivered card', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { id: 'item-1', status: 'done', change: 'export-csv', progress: known({ accepted: 'main', tasks: { done: 3, total: 3 } }) })];
    });
    await click(card('Export CSV', column('done')), 'Mettre à jour les spécifications');
    expect(gateway.started).toEqual([['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-sync', inputs: { change: 'export-csv' } }]]);
  });

  it('sends flow-accept with the change when you click « Accepter » (Accept a drafted change)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { id: 'item-1', change: 'export-csv', progress: known({ draftingBranch: true }) })];
    });
    await click(card('Export CSV'), 'Accepter');
    expect(gateway.started).toEqual([['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-accept', inputs: { change: 'export-csv' } }]]);
  });

  it('sends flow-review with the change when you click « Faire relire » on a draft (Review launched)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { id: 'item-1', change: 'export-csv', progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) })];
    });
    await click(card('Export CSV', column('design')), 'Faire relire');
    expect(gateway.started).toEqual([['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-review', inputs: { change: 'export-csv' } }]]);
    expect(text(root)).not.toContain('/flow:review');
  });

  it('reads « Relecture : 1 bloquant · 26 non bloquants · 23 détails » and « En attente de votre décision » on the card (Review waiting for a decision)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL, review: { status: 'waiting', blocking: 1, nonBlocking: 26, nitpick: 23 } }),
      })];
    });
    const shown = visibleText(card('Export CSV'));
    expect(shown).toContain('Relecture : 1 bloquant · 26 non bloquants · 23 détails');
    expect(shown).toContain('En attente de votre décision');
  });

  it('reads « Relecture : 0 bloquant · 1 non bloquant · 0 détail » and « Aucun bloquant » on the card (No finding of a severity)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL, review: { status: 'clean', blocking: 0, nonBlocking: 1, nitpick: 0 } }),
      })];
    });
    const shown = visibleText(card('Export CSV'));
    expect(shown).toContain('Relecture : 0 bloquant · 1 non bloquant · 0 détail');
    expect(shown).toContain('Aucun bloquant');
  });

  it('reads no review line on a card whose change has no review', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) })];
    });
    expect(text(card('Export CSV'))).not.toContain('Relecture :');
  });

  it('links « Voir le change » to change?item=<id> on every card with a change, and on no card without change (Review on a card)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { id: 'item-a' }),
        item('Export CSV', { id: 'item-e', progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) }),
        item('Flux', { id: 'item-f', status: 'done', progress: known({ accepted: 'main', tasks: { done: 3, total: 3 } }) }),
        item('Note', { id: 'item-n', change: null, progress: null }),
      ];
    });
    const seeChange = (title: string): HTMLAnchorElement[] =>
      [...card(title).querySelectorAll<HTMLAnchorElement>('a')].filter((a) => text(a) === 'Voir le change');
    for (const [title, id] of [['Audit', 'item-a'], ['Export CSV', 'item-e'], ['Flux', 'item-f']] as const) {
      const links = seeChange(title);
      expect(links, `« Voir le change » on the card of « ${title} »`).toHaveLength(1);
      expect(links[0]!.getAttribute('href')).toBe(`change?item=${id}`);
    }
    expect(seeChange('Note')).toHaveLength(0);
  });

  it('reads « Acceptation à fusionner », links to the drafting branch and offers « Fusionner » (Accepted in a run)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { progress: known({ draftingBranch: true, accepted: 'branch', draftingBranchUrl: DRAFTING_URL }) })];
    });
    const c = card('Export CSV', column('design'));
    expect(text(c)).toContain('Acceptation à fusionner');
    expect(c.querySelector(`a[href="${DRAFTING_URL}"]`)).not.toBeNull();
    expect([...c.querySelectorAll('.actions button')].map((b) => text(b))).toEqual(['Fusionner']);
    expect(buttonOf(c, 'Fusionner')!.classList.contains('primary')).toBe(true);
  });

  it('reads « Accepté », offers « Prêt » and says where « Prêt » validates the change (Accepted on main)', async () => {
    const accepted = item('Export CSV', { progress: known({ accepted: 'main' }) });
    await mount(() => {
      gateway.items = [accepted];
    });
    const c = card('Export CSV', column('design'));
    expect(text(c)).toContain('Accepté');
    expect(offers(c, ACTION.confirm)).toBe(true);
    expect(text(c)).toContain(stageLine('accepted', accepted));
  });

  it('reads « Archive à fusionner » in « Fait », links to the drafting branch and offers « Fusionner » alone (Archived in a run)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { status: 'done', progress: known({ archived: 'branch', tasks: { done: 12, total: 12 }, draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) })];
    });
    const c = card('Export CSV', column('done'));
    expect(text(c)).toContain('Archive à fusionner');
    expect(c.querySelector(`a[href="${DRAFTING_URL}"]`)).not.toBeNull();
    expect([...c.querySelectorAll('.actions button')].map((b) => text(b))).toEqual(['Fusionner']);
  });

  it('reads « progression inconnue » with its reason in « Conception » and offers no button (Unknown progress with runs)', async () => {
    const unknown = item('Export CSV', { runs: ['run-1'], progress: { known: false, reason: 'forge-unavailable' } });
    await mount(() => {
      gateway.items = [unknown];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Export CSV', column('design'));
    expect(text(c)).toContain('progression inconnue');
    expect(text(c)).toContain(progressReason('forge-unavailable', unknown));
    expect(c.querySelectorAll('.actions button'), 'the workflow buttons').toHaveLength(0);
  });

  it('reads « progression inconnue » in « Idée » for an untracked project and offers no « Rédiger le change » (Unknown progress without runs)', async () => {
    const untracked = item('Export CSV', { progress: { known: false, reason: 'untracked-project' } });
    await mount(() => {
      gateway.items = [untracked];
    });
    const c = card('Export CSV', column('idea'));
    expect(text(c)).toContain('progression inconnue');
    expect(text(c)).toContain(progressReason('untracked-project', untracked));
    expect(buttonOf(c, 'Rédiger le change')).toBeUndefined();
  });

  it('reads « 5 tâches sur 12 » and offers « Tout réaliser » on a card in « En cours » without active run (Change being applied)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { status: 'in-progress', progress: known({ tasks: { done: 5, total: 12 } }) })];
    });
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain('5 tâches sur 12');
    expect(offers(c, 'Tout réaliser')).toBe(true);
  });

  it('disables « Archiver » with « 1 tâche encore ouverte » next to it (One open task at delivery)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { status: 'done', progress: known({ tasks: { done: 11, total: 12 } }) })];
    });
    const c = card('Export CSV', column('done'));
    const archive = buttonOf(c, 'Archiver');
    expect(archive, 'the button « Archiver »').toBeDefined();
    expect(archive!.disabled).toBe(true);
    expect(text(c)).toContain('1 tâche encore ouverte');
  });

  it('reads « Pull request à ouvrir », links to change/<change> and offers only « Fusionner » at 12 / 12 in « En cours » (All tasks applied in a run)', async () => {
    const applied = item('Export CSV', { status: 'in-progress', runs: ['run-1'], progress: known({ tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv', changeBranchUrl: CHANGE_URL }) });
    await mount(() => {
      gateway.items = [applied];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain('12 tâches sur 12');
    expect(text(c)).toContain('Pull request à ouvrir');
    expect(text(c)).toContain(stageLine('pull-request-to-open', applied));
    expect(c.querySelector(`a[href="${CHANGE_URL}"]`)?.textContent).toBe('change/export-csv');
    expect([...c.querySelectorAll('.actions button')].map((b) => text(b))).toEqual(['Fusionner']);
    const merge = c.querySelector('.actions button')!;
    expectIconFirst(merge);
    expect(merge.querySelector('.pos-btn-icon')!.innerHTML).toBe(parsed(ACTION_ICON['merge']));
  });

  it('labels the branch link with the build branch of pack 0.11.0 that the API returns', async () => {
    const url = 'https://git.example/heysusan/susan/src/branch/feat/export-csv';
    const applied = item('Export CSV', { status: 'in-progress', runs: ['run-1'], progress: known({ tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv', changeBranchUrl: url }) });
    await mount(() => {
      gateway.items = [applied];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Export CSV', column('in-progress'));
    expect(c.querySelector(`a[href="${url}"]`)?.textContent).toBe('feat/export-csv');
    expect(text(c)).not.toContain('change/export-csv');
  });

  it('posts the merge route when you click « Fusionner » and shows the run as pending (Acceptance to merge)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { id: 'item-1', progress: known({ draftingBranch: true, accepted: 'branch', draftingBranchUrl: DRAFTING_URL }) })];
      gateway.hold = true;
    });
    await click(card('Export CSV', column('design')), 'Fusionner');

    expect(gateway.merged).toEqual(['item-1']);
    expect(gateway.started).toEqual([]);
    const lastRun = card('Export CSV').querySelector('.last-run')!;
    expect(text(lastRun)).toContain('En attente');
    expect(lastRun.querySelector('a[href="runs/run-9"]')).not.toBeNull();
  });

  it('says that nothing waits for a merge on 409 nothing_to_merge and offers « Fusionner » again (Nothing to merge)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        status: 'in-progress', runs: ['run-1'], progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv' }),
      })];
      runs.statuses.set('run-1', 'completed');
      gateway.mergeError = new GatewayRejectedError(409, 'nothing_to_merge');
    });
    await click(card('Export CSV', column('in-progress')), 'Fusionner');

    const c = card('Export CSV', column('in-progress'));
    expect(text(c.querySelector('[role="alert"]'))).toBe(NOTHING_TO_MERGE);
    expect(gateway.started).toEqual([]);
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  /** The paragraph of the card that holds `message`. */
  const paragraphOf = (c: HTMLElement, message: string): HTMLElement | undefined => [...c.querySelectorAll<HTMLElement>('p')].find((p) => text(p).includes(message));
  const lastMerge = (outcome: LastMerge['outcome'], branch = 'feat/export-csv'): LastMerge =>
    ({ run: 'run-m', branch, outcome, forgeStatus: null, commit: 'm1', after: null }) as LastMerge;

  it('shows the cause of the conflict with the link to the run at « Acceptation à fusionner », and offers « Fusionner » (Merge stopped on a conflict)', async () => {
    const merge = lastMerge('conflict', 'docs/propose-export-csv');
    await mount(() => {
      gateway.items = [item('Export CSV', {
        runs: ['run-m'], lastMerge: merge, progress: known({ draftingBranch: true, accepted: 'branch', draftingBranchUrl: DRAFTING_URL }),
      })];
      runs.statuses.set('run-m', 'failed');
    });
    const c = card('Export CSV', column('design'));
    expect(text(c)).toContain('Acceptation à fusionner');
    const cause = paragraphOf(c, mergeCause(merge)!);
    expect(cause, 'the paragraph of the conflict').toBeDefined();
    expect(cause!.querySelector('a[href="runs/run-m"]')).not.toBeNull();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('keeps an in-review card of 12 / 12 whose last merge reads main_moved in « À relire », with « main a avancé pendant la vérification », the link to the run and « Fusionner » (Merge refused with the pull request open)', async () => {
    const merge = lastMerge('main_moved');
    await mount(() => {
      gateway.items = [item('Export CSV', {
        status: 'in-review', runs: ['run-m'], lastMerge: merge,
        progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv' }),
      })];
      runs.statuses.set('run-m', 'completed');
    });
    const c = card('Export CSV', column('in-review'));
    const cause = paragraphOf(c, 'main a avancé pendant la vérification');
    expect(cause, 'the paragraph of main_moved').toBeDefined();
    expect(text(cause)).toContain(mergeCause(merge)!);
    expect(cause!.querySelector('a[href="runs/run-m"]')).not.toBeNull();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('keeps an in-review card of 12 / 12 whose last merge reads conflict in « À relire », with the cause of the conflict, the link to the run and « Fusionner » (Retry ended on a conflict)', async () => {
    const merge = lastMerge('conflict');
    await mount(() => {
      gateway.items = [item('Export CSV', {
        status: 'in-review', runs: ['run-m'], lastMerge: merge,
        progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv' }),
      })];
      runs.statuses.set('run-m', 'failed');
    });
    const c = card('Export CSV', column('in-review'));
    const cause = paragraphOf(c, mergeCause(merge)!);
    expect(cause, 'the paragraph of the conflict').toBeDefined();
    expect(cause!.querySelector('a[href="runs/run-m"]')).not.toBeNull();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('offers « Fusionner » and shows no cause of a failed merge on an in-review card of 12 / 12 without last merge (Pull request opened by hand)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        status: 'in-review', runs: ['run-1'], lastMerge: null,
        progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv' }),
      })];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Export CSV', column('in-review'));
    expect(offers(c, 'Fusionner')).toBe(true);
    expect(buttonOf(c, 'Fusionner')!.classList.contains('primary')).toBe(true);
    expect(text(c)).not.toMatch(/rien n'a été fusionné/i);
  });

  const TOOLING = '.awf/workflows/merge-change.yaml';
  const at = new Date('2026-12-16T10:00:00Z');
  /** A gated card of 12 / 12 on change/export-csv, in review, whose last merge run `run-m` ended with `outcome`. */
  const gatedCard = (outcome: LastMerge['outcome']): KanbanItem => item('Export CSV', {
    id: 'item-1', gated: true, status: 'in-review', runs: ['run-m'], lastMerge: lastMerge(outcome, 'change/export-csv'),
    progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv', changeBranchUrl: CHANGE_URL }),
  });
  const listed = (c: HTMLElement): string[] => [...c.querySelectorAll('li')].map((li) => text(li));

  it('lists the tooling paths of a 409 tooling_changed on the card, says what to do, starts no run and offers « Fusionner » again (Tooling paths changed)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        gated: true, status: 'in-progress', runs: ['run-1'],
        progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'change/export-csv', changeBranchUrl: CHANGE_URL }),
      })];
      runs.statuses.set('run-1', 'completed');
      gateway.mergeError = new GatewayRejectedError(409, 'tooling_changed', null, { paths: [TOOLING] });
    });
    await click(card('Export CSV', column('in-progress')), 'Fusionner');

    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain(toolingChanged('change/export-csv'));
    expect(listed(c)).toContain(TOOLING);
    expect(gateway.started).toEqual([]);
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('says on 403 not_an_acceptor that your account cannot move main and whom to ask (Merge posted by a non-acceptor)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { gated: true, progress: known({ draftingBranch: true, draftingBranchUrl: DRAFTING_URL }) })];
      gateway.mergeError = new GatewayRejectedError(403, 'not_an_acceptor');
    });
    await click(card('Export CSV', column('design')), 'Fusionner');

    const c = card('Export CSV', column('design'));
    expect(text(c.querySelector('[role="alert"]'))).toBe(NOT_AN_ACCEPTOR);
    expect(gateway.started).toEqual([]);
  });

  /** Mounts the gated card whose last merge ended with `outcome`, with `last` as the last event of its gate. */
  const mountGated = async (outcome: LastMerge['outcome'], last: GateEvent): Promise<HTMLElement> => {
    await mount(() => {
      gateway.items = [gatedCard(outcome)];
      runs.statuses.set('run-m', outcome === 'run_failed' ? 'failed' : 'completed');
      gateway.gates.set('item-1', { gated: true, events: [{ type: 'verification_requested', at, run: 'run-m', author: 'alice' } as GateEvent, last] });
    });
    expect(gateway.gateReads).toContain('item-1');
    return card('Export CSV');
  };

  it('says after main_moved that the new verification did not start for the tooling paths it names, and offers « Fusionner » (New verification stopped on the tooling paths)', async () => {
    const refused = { type: 'verification_refused', at, code: 'tooling_changed', paths: [TOOLING] } as GateEvent;
    const c = await mountGated('main_moved', refused);
    const cause = paragraphOf(c, mergeCause(lastMerge('main_moved', 'change/export-csv'), refused)!);
    expect(cause, 'the paragraph of the refusal').toBeDefined();
    expect(text(c)).toContain(TOOLING);
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('says after main_moved that the branch got a commit after the verification, and offers « Fusionner » (refusal branch_moved of Cause of a failed merge on its card)', async () => {
    const refused = { type: 'verification_refused', at, code: 'branch_moved' } as GateEvent;
    const c = await mountGated('main_moved', refused);
    expect(paragraphOf(c, mergeCause(lastMerge('main_moved', 'change/export-csv'), refused)!), 'the paragraph of the refusal').toBeDefined();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('says after main_moved that main moved during each of the last 4 verifications, and offers « Fusionner » (Limit of the verifications after main moved)', async () => {
    const refused = { type: 'verification_refused', at, code: 'reverification_limit' } as GateEvent;
    const c = await mountGated('main_moved', refused);
    expect(paragraphOf(c, mergeCause(lastMerge('main_moved', 'change/export-csv'), refused)!), 'the paragraph of the limit').toBeDefined();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('says that the tree the tests ran on is not the merge, and offers « Fusionner » (Tree of the verification not the merge)', async () => {
    const failed = { type: 'verification_failed', at, run: 'run-m', cause: 'tree_mismatch' } as GateEvent;
    const c = await mountGated('run_failed', failed);
    const cause = paragraphOf(c, mergeCause(lastMerge('run_failed', 'change/export-csv'), failed)!);
    expect(cause, 'the paragraph of tree_mismatch').toBeDefined();
    expect(cause!.querySelector('a[href="runs/run-m"]')).not.toBeNull();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('says that the branch no longer holds the commit the verification pushed, and offers « Fusionner » (Branch moved after the verification)', async () => {
    const failed = { type: 'verification_failed', at, run: 'run-m', cause: 'branch_head' } as GateEvent;
    const c = await mountGated('run_failed', failed);
    expect(paragraphOf(c, mergeCause(lastMerge('run_failed', 'change/export-csv'), failed)!), 'the paragraph of branch_head').toBeDefined();
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('reads « Vérifié : avance de main en attente » with m1 and the Secret nexus-gate, and offers no action (Advance waiting for the forge)', async () => {
    await mount(() => {
      gateway.items = [gatedCard('verified')];
      runs.statuses.set('run-m', 'completed');
    });
    const c = card('Export CSV');
    expect(text(c)).toContain(advancePending(lastMerge('verified', 'change/export-csv')));
    expect(c.querySelectorAll('.actions button')).toHaveLength(0);
  });

  it('opens « Historique de la porte » and says on its first line that the forge rejected the advance with 405 (Forge refusal in the history)', async () => {
    await mount(() => {
      gateway.items = [gatedCard('forge_refused')];
      runs.statuses.set('run-m', 'completed');
      gateway.gates.set('item-1', {
        gated: true,
        events: [
          { type: 'verification_requested', at: new Date('2026-12-16T10:00:00Z'), run: 'run-m', author: 'alice', commit: 'b0c1d2e3f4' } as GateEvent,
          { type: 'verification_passed', at: new Date('2026-12-16T10:05:00Z'), run: 'run-m', commit: 'a1b2c3d4e5' } as GateEvent,
          { type: 'forge_refused', at: new Date('2026-12-16T10:06:00Z'), commit: 'a1b2c3d4e5', status: 405 } as GateEvent,
        ],
      });
    });
    await click(card('Export CSV'), 'Historique de la porte');

    expect(gateway.gateReads).toContain('item-1');
    const [first] = listed(card('Export CSV'));
    expect(first).toMatch(/forge/);
    expect(first).toContain('405');
    expect(first).toMatch(/main n'a pas bougé/);
  });

  it('links to feat/export-csv and offers « Fusionner », enabled, on a card of 12 / 12 in « En cours » whose build branch is feat/export-csv', async () => {
    const url = 'https://git.example/heysusan/susan/src/branch/feat/export-csv';
    await mount(() => {
      gateway.items = [item('Export CSV', {
        status: 'in-progress', runs: ['run-1'], progress: known({ accepted: 'main', tasks: { done: 12, total: 12 }, changeBranch: 'feat/export-csv', changeBranchUrl: url }),
      })];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Export CSV', column('in-progress'));
    expect(c.querySelector(`a[href="${url}"]`)?.textContent).toBe('feat/export-csv');
    expect(offers(c, 'Fusionner')).toBe(true);
  });

  it('links « Voir la pull request » on a card in review, and no link without the address of the forge', async () => {
    const reviewed = item('Export CSV', {
      status: 'in-review', runs: ['run-1'], repository: 'gplanchat/witness',
      buildBranch: { name: 'test/smoke', defaultBranch: 'main', ahead: 3, pullRequest: 12 },
    });
    await mount(() => {
      gateway.items = [reviewed];
      runs.statuses.set('run-1', 'completed');
    }, { forge: 'https://forgejo.example' });
    const link = [...card('Export CSV', column('in-review')).querySelectorAll('a')].find((a) => text(a) === 'Voir la pull request');
    expect(link?.getAttribute('href')).toBe('https://forgejo.example/gplanchat/witness/pulls/12');

    await mount(() => {
      gateway.items = [reviewed];
      runs.statuses.set('run-1', 'completed');
    });
    expect(text(card('Export CSV', column('in-review')))).not.toContain('Voir la pull request');
  });

  it('disables « Tout réaliser » in « Prêt » at 12 / 12 with the message of all-tasks-done (Every task done before the apply)', async () => {
    const done = item('Export CSV', { status: 'ready', progress: known({ tasks: { done: 12, total: 12 } }) });
    await mount(() => {
      gateway.items = [done];
    });
    const c = card('Export CSV', column('ready'));
    const apply = buttonOf(c, 'Tout réaliser');
    expect(apply, 'the button « Tout réaliser »').toBeDefined();
    expect(apply!.disabled).toBe(true);
    expect(text(c)).toContain(reasonOf(done, 'all-tasks-done'));
  });

  it('says that a run is already in progress on a 409 run_active, and reads the items again (Second launch refused)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { status: 'ready' })];
      gateway.startError = new GatewayRejectedError(409, 'run_active');
    });
    const before = gateway.reads;
    await click(card('Export CSV'), 'Tout réaliser');
    expect(text(card('Export CSV'))).toContain(RUN_ACTIVE);
    expect(gateway.reads).toBeGreaterThan(before);
  });

  it('passes the visibility it is given to follow, and reads once when the page becomes visible (Hidden page)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    expect(board.follow).toHaveBeenCalledTimes(1);
    expect(vi.mocked(board.follow).mock.calls[0]![1]).toBe(visibility);

    const before = gateway.reads;
    visible.next(true);
    await afterDebounce();
    expect(gateway.reads).toBe(before + 1);
  });

  it('launches flow-update with the trimmed text of « Corrections à apporter » (Fixes written)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { id: 'item-1', change: 'export-csv', progress: known({ draftingBranch: true }) })];
    });
    await click(card('Export CSV'), 'Traiter les remarques');
    const p = panel();
    const input = field(p, 'Corrections à apporter');
    input.value = '  Préciser le format CSV  ';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    await submit(p);

    expect(gateway.started).toEqual([
      ['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-update', inputs: { change: 'export-csv', request: 'Préciser le format CSV' } }],
    ]);
  });

  it('launches nothing and says that the corrections are required for an empty field (Empty field)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { progress: known({ draftingBranch: true }) })];
    });
    await click(card('Export CSV'), 'Traiter les remarques');
    const p = panel();
    await submit(p);

    expect(gateway.started).toEqual([]);
    const input = field(panel(), 'Corrections à apporter');
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(input)).toContain(CORRECTIONS_REQUIRED);
  });

  it('launches flow-resolve with the Blockers and no fixes for an empty field on a review to revise (Blockers to resolve)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', {
        id: 'item-1', change: 'export-csv',
        progress: known({ draftingBranch: true, review: { status: 'revise', blocking: 1, nonBlocking: 0, nitpick: 0 } }),
      })];
    });
    await click(card('Export CSV'), 'Traiter les remarques');
    const p = panel();
    await submit(p);

    expect(gateway.started).toEqual([
      ['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-resolve', inputs: { change: 'export-csv', findings: 'blocking' } }],
    ]);
  });

  it('follows each launching button with « Pas encore d\'estimation » (Estimate unavailable)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit'),
        item('Export CSV', { progress: known({ draftingBranch: true }) }),
        item('Flux', { status: 'ready' }),
        item('Graphe', { status: 'done', progress: known({ tasks: { done: 3, total: 3 } }) }),
      ];
    });
    const launchers = cards().flatMap((c) => [...c.querySelectorAll<HTMLButtonElement>('button')].filter((b) => LAUNCHING.includes(text(b))));
    expect(launchers.map((b) => text(b)).sort()).toEqual(['Accepter', 'Archiver', 'Faire relire', 'Mettre à jour les spécifications', 'Rédiger le change', 'Tout réaliser', 'Traiter les remarques']);
    launchers.forEach((b) => {
      const scope = b.closest('article')!;
      const estimate = [...scope.querySelectorAll('*')].find(
        (e) => e.children.length === 0 && text(e) === NO_ESTIMATE && (b.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0,
      );
      expect(estimate, `« ${NO_ESTIMATE} » after « ${text(b)} »`).toBeDefined();
    });
    const estimates = cards().flatMap((c) => [...c.querySelectorAll('*')].filter((e) => e.children.length === 0 && text(e) === NO_ESTIMATE));
    expect(estimates).toHaveLength(launchers.length);
  });

  it('follows « Tout réaliser » with the estimate of the gateway (Estimate known)', async () => {
    await mount(() => {
      estimates.answer = { runs: 3, median: { totalMicros: 500000, tokens: 182000 } };
      gateway.items = [item('Flux', { status: 'ready' })];
    });
    const c = card('Flux', column('ready'));
    const apply = buttonOf(c, 'Tout réaliser');
    expect(apply, 'the button « Tout réaliser »').toBeDefined();
    const spaced = (s: string): string => s.replace(/[\u202F\u00A0]/g, ' ');
    const estimate = [...c.querySelectorAll('*')].find(
      (e) => e.children.length === 0 && spaced(text(e)) === '0,50 € · 182 k jetons · estimation' && (apply!.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0,
    );
    expect(estimate, '« 0,50 € · 182 k jetons · estimation » after « Tout réaliser »').toBeDefined();
    expect(text(c)).not.toContain(NO_ESTIMATE);
  });

  it('reads the estimate of susan and flow-apply once for two cards (One read per workflow)', async () => {
    await mount(() => {
      gateway.items = [item('Flux', { status: 'ready' }), item('Graphe', { status: 'ready' })];
    });
    expect(offers(card('Flux', column('ready')), 'Tout réaliser')).toBe(true);
    expect(offers(card('Graphe', column('ready')), 'Tout réaliser')).toBe(true);
    expect(estimates.calls.filter(([p, w]) => p === 'susan' && w === 'openspec-tdd/flow-apply')).toHaveLength(1);
  });

  it('disables « Rédiger le change » on an idea whose change name has no type, and says why (Idea captured before pack 0.11)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { change: 'audit' })];
    });
    const c = card('Audit', column('idea'));
    expect(buttonOf(c, 'Rédiger le change')?.disabled).toBe(true);
    expect(text(c)).toContain(UNTYPED_NAME);
  });

  it('moves the card to « Conception » with a link to the run before the items are read again (Drafting launched)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { id: 'item-1', change: 'feat-audit' })];
      gateway.hold = true;
    });
    expect(columnOfCard('Audit')).toBe('idea');
    await click(card('Audit'), 'Rédiger le change');

    expect(gateway.started.map(([, spec]) => spec.workflow)).toEqual(['openspec-tdd/flow-propose']);
    expect(columnOfCard('Audit')).toBe('design');
    expect(card('Audit', column('design')).querySelector('a[href="runs/run-9"]')).not.toBeNull();
  });

  it('keeps the card in its column, shows the refusal and offers the action again on a 502 run_not_started (Operator refusal)', async () => {
    const refusal = { title: 'Identifiants du projet manquants', hint: 'Créez le fichier forge-token du projet.' };
    await mount(() => {
      gateway.items = [item('Audit', { change: 'feat-audit' })];
      gateway.startError = new GatewayRejectedError(502, 'run_not_started', refusal);
    });
    await click(card('Audit'), 'Rédiger le change');

    expect(columnOfCard('Audit')).toBe('idea');
    const c = card('Audit');
    expect(text(c)).toContain(launchNotStarted('draft', refusal));
    expect(offers(c, 'Rédiger le change')).toBe(true);
  });

  it('says which repository the dashboard cannot read when a run is not started for its clone (repository_unreadable)', async () => {
    const refusal = {
      title: 'Le tableau de bord ne peut pas lire la branche « main » du dépôt « heysusan/susan-dev »',
      hint: "Soit le compte de forge du tableau de bord n'a pas accès à ce dépôt, soit la branche n'existe pas. Donnez à ce compte l'accès en lecture au dépôt sur Forgejo, ou créez la branche, puis relancez l'action.",
    };
    await mount(() => {
      gateway.items = [item('Audit', { change: 'feat-audit' })];
      gateway.startError = new GatewayRejectedError(502, 'run_not_started', refusal);
    });
    await click(card('Audit'), 'Rédiger le change');

    const c = card('Audit');
    expect(text(c)).toContain(`Le run n'a pas démarré. ${refusal.title}. ${refusal.hint}`);
    expect(text(c)).not.toContain('sans en donner la raison');
    expect(offers(c, 'Rédiger le change')).toBe(true);
  });

  it('offers no launching action nor « Prêt » and says why with data-local-writes="false" (Ingress without the sign-in)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit'),
        item('Export CSV', { progress: known({ draftingBranch: true }) }),
        item('Flux', { progress: known({ accepted: 'main' }) }),
        item('Graphe', { status: 'ready' }),
        item('Hublot', { status: 'done', progress: known({ tasks: { done: 3, total: 3 } }) }),
      ];
    }, { localWrites: 'false' });

    expect(cards()).toHaveLength(5);
    cards().forEach((c) => {
      Object.values(ACTION).forEach((label) => expect(buttonOf(c, label), `« ${label} » on « ${text(c)} »`).toBeUndefined());
    });
    expect(text(root)).toContain(NO_LOCAL_WRITES);
  });

  it('offers « Répondre » with no estimate and no launching action (Question of a run)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { status: 'awaiting-answer', runs: ['run-1'] })];
      runs.statuses.set('run-1', 'completed');
    });
    const c = card('Audit', column('awaiting-answer'));
    const answers = [...c.querySelectorAll<HTMLButtonElement>('button')].filter((b) => text(b) === 'Répondre');
    expect(answers).toHaveLength(1);
    const answer = answers[0]!;
    expect(answer.disabled).toBe(false);
    expect(answer.className).toBe('pos-button primary');
    expect(answer.hasAttribute('data-opens-discussion')).toBe(true);
    expect(c.querySelector('a[href^="requests"]')).toBeNull();
    expect(c.querySelector('.estimate')).toBeNull();
    LAUNCHING.forEach((label) => expect(offers(c, label)).toBe(false));
  });

  it('reads the items once for three feed events within 50 ms (Run ended)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    const before = gateway.reads;
    feed.next({ type: 'item' });
    feed.next({ type: 'run', runId: 'run-1' });
    feed.next({ type: 'item' });
    await afterDebounce();

    expect(gateway.reads).toBe(before + 1);
  });
});

/** The shadow root of the gauge of `project` on the page. */
const gaugeOf = (project: string): ShadowRoot => {
  const host = root.querySelector(`nexus-budget-gauge[project="${project}"]`);
  expect(host, `the gauge of « ${project} »`).not.toBeNull();
  expect(host!.shadowRoot, `the shadow root of the gauge of « ${project} »`).not.toBeNull();
  return host!.shadowRoot!;
};
const hrefs = (scope: ParentNode): (string | null)[] => [...scope.querySelectorAll('a')].map((a) => a.getAttribute('href'));

describe('Budget on the board of changes', () => {
  it('reads « Plafond atteint » on the gauge of acme over its cap and links to its Budget page (Board of a project over its cap)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: 'acme' })];
      budgets.entries = [acmeOver];
    });
    const gauge = gaugeOf('acme');
    expect(plain(gauge.textContent)).toContain('Plafond atteint');
    expect(plain(gauge.textContent)).toContain("52,00 € sur 50,00 € · 104 % · jusqu'au 31 déc.");
    expect(hrefs(gauge)).toContain('/budget?project=acme');
  });

  it('shows the title and hint on the gauge of acme and the figures on the gauge of beta (Board with an unreadable project)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: 'acme' }), item('Badge', { project: 'beta' })];
      budgets.entries = [acmeUnreadable, betaOk];
    });
    const acme = plain(gaugeOf('acme').textContent);
    expect(acme).toContain('La dépense du projet « acme » ne peut pas être lue');
    expect(acme).toContain('Aucune nouvelle exécution du projet ne démarre tant que sa dépense reste illisible');
    expect(acme).not.toMatch(/€|%/);
    expect(plain(gaugeOf('beta').textContent)).toContain("10,00 € sur 50,00 € · 20 % · jusqu'au 31 déc.");
  });

  it('shows « Arrêté pour budget » and a link to the Budget page on a card stopped for budget, and neither on another card (Board card of an item stopped for budget)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { project: 'acme', status: 'in-progress', progress: known({ tasks: { done: 5, total: 12 } }), stoppedForBudget: true }),
        item('Badge', { project: 'acme', status: 'in-progress', progress: known({ tasks: { done: 2, total: 12 } }), stoppedForBudget: false }),
      ];
      budgets.entries = [acmeOver];
    });
    const stopped = card('Audit', column('in-progress'));
    expect(bare(text(stopped))).toContain('⊘ Arrêté pour budget');
    expect(visibleText(stopped)).toContain('Arrêté pour budget');
    expect(hrefs(stopped)).toContain('/budget?project=acme');
    const other = card('Badge', column('in-progress'));
    expect(text(other)).not.toContain('Arrêté pour budget');
    expect(hrefs(other)).not.toContain('/budget?project=acme');
  });
});

describe('Editing a card of the board', () => {
  it('gives a project to an idea without one, then « Rédiger le change » is offered', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: null, progress: null, change: 'feat-audit' })];
    });
    expect(offers(card('Audit'), ACTION.draft)).toBe(false);
    expect(text(card('Audit'))).toContain('Attribuez-lui un projet');

    const input = field(card('Audit'), 'Attribuer un projet');
    input.value = 'acme/api';
    expectIconFirst(buttonOf(card('Audit'), 'Attribuer')!);
    await click(card('Audit'), 'Attribuer');

    expect(gateway.assigned).toEqual([['Audit', 'acme/api']]);
    expect(offers(card('Audit'), ACTION.draft)).toBe(true);
    expect(buttonOf(card('Audit'), 'Attribuer')).toBeUndefined();
    expect(buttonOf(card('Audit'), ACTION.draft)!.querySelector('.pos-btn-icon')!.innerHTML).toBe(parsed(ACTION_ICON.draft));
  });

  it('closes a card after its confirmation, even where runs cannot be launched', async () => {
    await mount(() => {
      gateway.items = [item('Audit'), item('Badge')];
    }, { localWrites: 'false' });

    expectIconFirst(buttonOf(card('Audit'), 'Fermer')!);
    await click(card('Audit'), 'Fermer');
    expectIconFirst(buttonOf(card('Audit'), 'Confirmer la fermeture')!);
    expectIconFirst(buttonOf(card('Audit'), 'Garder l’idée')!);
    await click(card('Audit'), 'Fermer');
    await click(card('Audit'), 'Confirmer la fermeture');

    expect(gateway.closed).toEqual([['Audit', '']]);
    expect(cards().map((c) => text(c.querySelector('h4')))).toEqual(['Badge']);
  });
});

describe('A card whose project is a repository without cluster project', () => {
  it('keeps its actions enabled and shows the repository as its project (Repository not yet a project)', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { project: 'acme/api', change: 'feat-audit', progress: null }),
        item('Badge', { project: 'acme/api', progress: known({ accepted: 'main' }) }),
      ];
    });
    expect(offers(card('Audit'), ACTION.draft)).toBe(true);
    expect(text(card('Audit'))).not.toContain('Attribuez-lui un projet');
    expect(text(card('Audit'))).toContain('acme/api');
    expect(offers(card('Badge'), 'Prêt')).toBe(true);
    expect(text(card('Badge'))).not.toContain('uniquement');
  });

  it('reads « Préparation du projet… » on the pending launch button, disabled and busy, until the start answers (First run of a repository)', async () => {
    const answer = new Subject<string>();
    await mount(() => {
      gateway.items = [item('Audit', { project: 'acme/api', change: 'feat-audit', progress: null })];
      gateway.pendingStart = answer;
    });
    await click(card('Audit'), ACTION.draft);

    const pending = buttonOf(card('Audit'), PREPARING_PROJECT);
    expect(pending, 'the button « Préparation du projet… »').toBeDefined();
    expect(pending!.disabled).toBe(true);
    expect(pending!.getAttribute('aria-busy')).toBe('true');
    expect(buttonOf(card('Audit'), ACTION.draft)).toBeUndefined();

    answer.next('run-9');
    answer.complete();
    await settle();
    expect(buttonOf(card('Audit'), PREPARING_PROJECT)).toBeUndefined();
  });

  it.each([
    ['a repository that a cluster project holds', 'acme/web'],
    ['a project name', 'susan'],
  ])('keeps the usual label on the pending launch button of %s', async (_, project) => {
    await mount(() => {
      gateway.items = [item('Audit', { project, change: 'feat-audit', progress: null })];
      gateway.pendingStart = new Subject<string>();
    });
    await click(card('Audit'), ACTION.draft);

    const pending = buttonOf(card('Audit'), ACTION.draft);
    expect(pending?.disabled).toBe(true);
    expect(pending?.hasAttribute('aria-busy')).toBe(false);
    expect(buttonOf(card('Audit'), PREPARING_PROJECT)).toBeUndefined();
  });
});

const milestone = (id: number, title: string, over: Partial<Milestone> = {}): Milestone => ({
  id, title, dueOn: new Date('2026-12-20T00:00:00Z'), state: 'open', late: false, ...over,
});

/** The native select of the page whose label reads `name`. */
function selectOf(name: string): HTMLSelectElement {
  const label = [...root.querySelectorAll<HTMLLabelElement>('label')].find((l) => text(l) === name);
  expect(label, `the label « ${name} »`).toBeDefined();
  const control = root.getElementById(label!.htmlFor);
  expect(control, `the select « ${name} »`).toBeInstanceOf(HTMLSelectElement);
  return control as HTMLSelectElement;
}
const choose = async (name: string, value: string): Promise<void> => {
  const s = selectOf(name);
  s.value = value;
  s.dispatchEvent(new Event('change', { bubbles: true }));
  await settle();
};
const addClient = async (client: string): Promise<void> => {
  const input = field(root as unknown as HTMLElement, 'Ajouter un client');
  input.value = client;
  input.closest('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
};
const lastFilter = () => kanban.calls.at(-1)!.filter;
const query = (): string => decodeURIComponent(window.location.search);
const filters = (): HTMLElement => {
  const found = root.querySelector<HTMLElement>('.filters');
  expect(found, 'the filters of the kanban').not.toBeNull();
  return found!;
};
const lanes = (): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('section.lane')];

const CLIENTS = (): KanbanItem[] => [
  item('Audit', { client: 'acme', repository: 'acme/web', priority: 'P1' }),
  item('Badge', { client: 'acme', repository: 'acme/api', priority: 'P0' }),
  item('Carte', { client: 'beta', repository: 'beta/site', priority: 'P2' }),
  item('Devis', { client: 'gamma', repository: 'gamma/app', priority: 'P3' }),
  item('Écran', { client: 'delta', repository: 'delta/app', priority: 'P2' }),
];

describe('The top of the kanban page', () => {
  it('reads « {N} cartes, {M} clients » and links « Nouvelle idée » to the backlog', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    expect(text(root.querySelector('.summary'))).toBe('5 cartes, 4 clients');
    const idea = [...root.querySelectorAll<HTMLAnchorElement>('a')].find((a) => text(a) === 'Nouvelle idée');
    expect(idea?.getAttribute('href')).toBe('backlog');
    expect(idea?.classList.contains('pos-button')).toBe(true);
  });

  it('shows the cards whose title, repository or change holds the search, and keeps it in the URL', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    const search = field(root as unknown as HTMLElement, 'Rechercher une carte');
    search.value = 'gamma';
    search.dispatchEvent(new Event('input', { bubbles: true }));
    await settle();
    expect(cards().map((c) => text(c.querySelector('h4')))).toEqual(['Devis']);
    expect(query()).toBe('?q=gamma');
  });
});

describe('The client filter of the kanban', () => {
  it('reads the selection of the URL in a single read of the board', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    }, { query: '?client=acme&client=beta&priority=P1&lanes=client' });
    expect(kanban.calls).toHaveLength(1);
    expect(lastFilter()).toEqual({ clients: ['acme', 'beta'], repositories: [], priorities: ['P1'], milestone: null });
    expect(selectOf('Couloirs').value).toBe('client');
  });

  it('adds two clients, removes one with its ×, then clears them, the request and the URL following', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    await addClient('acme');
    await addClient('beta');
    expect(lastFilter().clients).toEqual(['acme', 'beta']);
    expect(query()).toBe('?client=acme&client=beta');
    expect(cards().map((c) => text(c.querySelector('h4'))).sort()).toEqual(['Audit', 'Badge', 'Carte']);

    const remove = root.querySelector<HTMLButtonElement>('button[aria-label="Retirer acme du filtre"]');
    expect(remove, 'the × of acme').not.toBeNull();
    remove!.click();
    await settle();
    expect(lastFilter().clients).toEqual(['beta']);
    expect(query()).toBe('?client=beta');

    await click(filters(), 'Tout effacer');
    expect(lastFilter().clients).toEqual([]);
    expect(query()).toBe('');
    expect(cards()).toHaveLength(5);
  });

  it('lists the clients of the board in the datalist and suggests the three with the most cards', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    expect([...root.querySelectorAll('#board-clients option')].map((o) => (o as HTMLOptionElement).value).sort()).toEqual(['acme', 'beta', 'delta', 'gamma']);
    const suggestions = [...filters().querySelectorAll<HTMLButtonElement>('button.suggestion')].map((b) => text(b));
    expect(suggestions).toEqual(['+ acme', '+ beta', '+ delta']);

    await click(filters(), '+ beta');
    expect(lastFilter().clients).toEqual(['beta']);
    expect([...filters().querySelectorAll('button.suggestion')].map((b) => text(b))).not.toContain('+ beta');
  });

  it('saves the selection as a named view and applies it again', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    await addClient('acme');
    await click(filters(), 'Enregistrer comme vue');
    const name = field(root as unknown as HTMLElement, 'Nom de la vue');
    name.value = 'Acme seul';
    name.closest('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await settle();
    expect(views.views).toEqual([{ name: 'Acme seul', query: 'client=acme' }]);

    await click(filters(), 'Tout effacer');
    await click(filters(), 'Acme seul');
    expect(lastFilter().clients).toEqual(['acme']);
    expect(query()).toBe('?client=acme');
  });

  it('asks for a name before saving a view', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    await click(filters(), 'Enregistrer comme vue');
    const name = field(root as unknown as HTMLElement, 'Nom de la vue');
    name.closest('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await settle();
    expect(views.views).toEqual([]);
    expect(name.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(name)).toContain('Saisissez un nom');
  });

  it('keeps the view for this page and says why when the browser blocks its storage', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    views.blocked = true;
    await click(filters(), 'Enregistrer comme vue');
    const name = field(root as unknown as HTMLElement, 'Nom de la vue');
    name.value = 'Acme';
    name.closest('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await settle();
    expect(buttonOf(filters(), 'Acme')).toBeDefined();
    expect(text(filters())).toContain("n'est gardée que sur cette page");
  });
});

describe('The priority, milestone and lane filters of the kanban', () => {
  it('toggles a priority chip with aria-pressed, then « Toutes priorités » clears them', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    const chip = (label: string) => buttonOf(filters(), label)!;
    expect(chip('Toutes priorités').getAttribute('aria-pressed')).toBe('true');
    await click(filters(), 'P0');
    await click(filters(), 'P1');
    expect(chip('P0').getAttribute('aria-pressed')).toBe('true');
    expect(chip('Toutes priorités').getAttribute('aria-pressed')).toBe('false');
    expect(lastFilter().priorities).toEqual(['P0', 'P1']);
    expect(query()).toBe('?priority=P0&priority=P1');

    await click(filters(), 'Toutes priorités');
    expect(lastFilter().priorities).toEqual([]);
    expect(query()).toBe('');
  });

  it('offers the milestones of the cards, sends one to the server, and filters the late cards in the page', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { milestone: milestone(7, 'v1', { late: true }) }),
        item('Badge', { milestone: milestone(8, 'v2') }),
        item('Carte'),
      ];
    });
    expect([...selectOf('Milestone').options].map((o) => o.text)).toEqual(['Toutes', 'Échéance cette semaine', 'En retard', 'Sans milestone', 'v1', 'v2']);

    await choose('Milestone', 'late');
    expect(cards().map((c) => text(c.querySelector('h4')))).toEqual(['Audit']);
    expect(query()).toBe('?milestone=late');

    await choose('Milestone', '8');
    expect(lastFilter().milestone).toBe(8);
    expect(cards().map((c) => text(c.querySelector('h4')))).toEqual(['Badge']);
    expect([...selectOf('Milestone').options].map((o) => o.text)).toContain('v1');
  });

  it('groups the cards in one lane a client, each lane holding the seven columns, and keeps the choice in the URL', async () => {
    await mount(() => {
      gateway.items = [...CLIENTS(), item('Flux', { status: 'ready' })];
    });
    await choose('Couloirs', 'client');
    expect(query()).toBe('?lanes=client');
    const found = lanes();
    expect(found.map((l) => text(headingOf(l)))).toEqual(['acme 2', 'beta 1', 'delta 1', 'gamma 1', 'Sans client 1']);
    expect([...found[0]!.querySelectorAll('article')].map((a) => text(a.querySelector('.title')))).toEqual(['Badge', 'Audit']);
    expect(found[0]!.querySelectorAll('section.column')).toHaveLength(7);
    expect(card('Flux', found[4]!)).toBeDefined();
  });

  it('groups the cards by priority in the order P0 to P3', async () => {
    await mount(() => {
      gateway.items = CLIENTS();
    });
    await choose('Couloirs', 'priority');
    expect(lanes().map((l) => text(headingOf(l)))).toEqual(['P0 1', 'P1 1', 'P2 2', 'P3 1']);
  });

  it('groups the cards by repository, in alphabetical order, the repository in mono and the cards without one last', async () => {
    await mount(() => {
      gateway.items = [...CLIENTS(), item('Flux', { status: 'ready' })];
    });
    expect([...selectOf('Couloirs').options].map((o) => o.text)).toEqual(['Aucun', 'Par client', 'Par dépôt', 'Par milestone', 'Par priorité']);
    await choose('Couloirs', 'repository');
    expect(query()).toBe('?lanes=repository');
    expect(lanes().map((l) => text(headingOf(l)))).toEqual(['acme/api 1', 'acme/web 1', 'beta/site 1', 'delta/app 1', 'gamma/app 1', 'Sans dépôt 1']);
    expect(lanes()[0]!.querySelector('.mono')?.textContent).toBe('acme/api');
  });

  it('groups the cards by milestone, the cards without one last', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { milestone: milestone(7, 'v1') }), item('Badge')];
    });
    await choose('Couloirs', 'milestone');
    expect(lanes().map((l) => text(headingOf(l)))).toEqual(['v1 1', 'Sans milestone 1']);
  });
});

describe('The columns and the cards of the kanban', () => {
  it('shows 20 cards of 25 with « Afficher 5 cartes de plus », then all of them', async () => {
    await mount(() => {
      gateway.items = Array.from({ length: 25 }, (_, i) => item(`Idée ${String(i).padStart(2, '0')}`));
    });
    expect(column('idea').querySelectorAll('article')).toHaveLength(20);
    expect(plain(text(headingOf(column('idea'))))).toContain('25');
    await click(column('idea'), 'Afficher 5 cartes de plus');
    expect(kanban.calls.at(-1)?.perColumn).toBe(40);
    expect(column('idea').querySelectorAll('article')).toHaveLength(25);
    expect(buttonOf(column('idea'), 'Afficher 5 cartes de plus')).toBeUndefined();
  });

  it('shows the priority as text, the repository, the milestone and its lateness on a card', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { priority: 'P0', client: 'acme', repository: 'acme/web', milestone: milestone(7, 'v1', { late: true }) }),
        item('Badge', { priority: 'P3' }),
      ];
    });
    const audit = card('Audit');
    expect(text(audit.querySelector('.priority'))).toBe('P0');
    expect(text(audit.querySelector('.repo'))).toBe('acme/web');
    expect(audit.querySelector('a.repo')?.getAttribute('href')).toBe('client?owner=acme');
    expect(card('Badge').querySelector('a.repo')).toBeNull();
    expect(text(audit.querySelector('.milestone'))).toBe('v1 · en retard');
    expect(text(card('Badge').querySelector('.milestone'))).toBe('Sans milestone');
  });

  it('says the last run by glyph and text: failure, running, awaiting answer', async () => {
    await mount(() => {
      gateway.items = [
        item('Audit', { status: 'in-progress', runs: ['run-1'] }),
        item('Badge', { status: 'ready', runs: ['run-2'] }),
        item('Carte', { status: 'awaiting-answer', runs: ['run-3'] }),
      ];
      runs.statuses.set('run-1', 'running');
      runs.statuses.set('run-2', 'failed');
      runs.statuses.set('run-3', 'running');
    });
    expect(text(card('Audit').querySelector('.last-run'))).toContain('En cours');
    expect(text(card('Badge').querySelector('.last-run'))).toContain('✕ En échec');
    expect(text(card('Carte').querySelector('.last-run'))).toContain('⏸');
    expect(visibleText(card('Carte').querySelector('.last-run')!)).toContain('En attente de votre réponse');
  });

  it('says at which step the last run failed and why, with « Voir le run »', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { status: 'ready', runs: ['run-1'] }), item('Badge', { status: 'ready', runs: ['run-2'] })];
      runs.statuses.set('run-1', 'failed');
      runs.statuses.set('run-2', 'failed');
      causes.set('run-1', { step: 'apply', reason: null, summary: 'ValueError: the change has no tasks' });
    });
    const line = card('Audit').querySelector('.last-run')!;
    expect(text(line)).toBe("✕ En échec à l'étape apply : ValueError: the change has no tasks Voir le run");
    const link = [...line.querySelectorAll('a')].find((a) => text(a) === 'Voir le run');
    expect(link?.getAttribute('href')).toBe('runs/run-1');
    expect(link?.getAttribute('aria-label')).toBe('Voir le run run-1');
    expect(text(card('Badge').querySelector('.last-run'))).toBe('✕ En échec Run run-2');
  });
});

describe('Changing the priority and the milestone from a card', () => {
  const v1 = milestone(7, 'v1');
  const v0 = milestone(6, 'v0', { state: 'closed' });
  const cardSelect = (scope: HTMLElement, name: string): HTMLSelectElement => field(scope, name) as unknown as HTMLSelectElement;
  const pick = async (select: HTMLSelectElement, value: string): Promise<void> => {
    select.value = value;
    select.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
  };
  const open = async (title: string): Promise<HTMLElement> => {
    await click(card(title), 'Modifier');
    return card(title);
  };

  it('opens « Modifier » as a disclosure whose panel holds the priority and the milestone', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { repository: 'acme/web' })];
      kanban.milestoneLists.set('acme/web', { milestones: [v1, v0], state: 'fresh' });
    });
    const toggle = buttonOf(card('Audit'), 'Modifier')!;
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(toggle.getAttribute('aria-label')).toBe('Modifier la priorité et la milestone de « Audit »');
    const panel = root.getElementById(toggle.getAttribute('aria-controls')!)!;
    expect(panel.hidden).toBe(true);

    const audit = await open('Audit');
    expect(buttonOf(audit, 'Modifier')!.getAttribute('aria-expanded')).toBe('true');
    expect(root.getElementById(toggle.getAttribute('aria-controls')!)!.hidden).toBe(false);
    expect([...cardSelect(audit, 'Priorité').options].map((o) => o.text)).toEqual(['P0', 'P1', 'P2', 'P3']);
    expect(cardSelect(audit, 'Priorité').value).toBe('P2');
    expect([...cardSelect(audit, 'Milestone').options].map((o) => o.text)).toEqual(['Sans milestone', 'v1']);
    expect(kanban.milestoneReads).toEqual(['acme/web']);

    await click(audit, 'Modifier');
    expect(buttonOf(card('Audit'), 'Modifier')!.getAttribute('aria-expanded')).toBe('false');
  });

  it('shows the new priority at once, saves it and reads the board again, the focus staying on the select', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { repository: 'acme/web' })];
      kanban.milestoneLists.set('acme/web', { milestones: [], state: 'fresh' });
    });
    const answer = new Subject<void>();
    kanban.pendingWrite = answer;
    const select = cardSelect(await open('Audit'), 'Priorité');
    select.focus();
    const reads = kanban.calls.length;

    await pick(select, 'P0');
    expect(text(card('Audit').querySelector('.priority'))).toBe('P0');
    expect(root.activeElement).toBe(select);
    answer.next();
    await settle();

    expect(kanban.writes).toEqual([{ id: 'Audit', priority: 'P0' }]);
    expect(kanban.calls.length).toBe(reads + 1);
    expect(text(card('Audit').querySelector('.priority'))).toBe('P0');
    expect(cardSelect(card('Audit'), 'Priorité').value).toBe('P0');
    expect(root.activeElement).toBe(select);
    expect(card('Audit').querySelector('[role="alert"]')).toBeNull();
  });

  it('puts the priority back and says what happened and what to do when the server does not answer', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { repository: 'acme/web' })];
      kanban.milestoneLists.set('acme/web', { milestones: [], state: 'fresh' });
    });
    kanban.writeError = new GatewayUnreachableError();

    await pick(cardSelect(await open('Audit'), 'Priorité'), 'P0');

    expect(text(card('Audit').querySelector('.priority'))).toBe('P2');
    expect(cardSelect(card('Audit'), 'Priorité').value).toBe('P2');
    expect(text(card('Audit').querySelector('[role="alert"]'))).toBe(planFailure('priority', 'unreachable', 'P2'));
  });

  it('attaches the card to an open milestone of its repository, then detaches it with « Sans milestone »', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { repository: 'acme/web' })];
      kanban.milestoneLists.set('acme/web', { milestones: [v1, v0], state: 'fresh' });
    });
    await pick(cardSelect(await open('Audit'), 'Milestone'), '7');
    expect(text(card('Audit').querySelector('.milestone'))).toBe('v1');
    await pick(cardSelect(card('Audit'), 'Milestone'), '');
    expect(kanban.writes).toEqual([{ id: 'Audit', milestone: 7 }, { id: 'Audit', milestone: null }]);
    expect(text(card('Audit').querySelector('.milestone'))).toBe('Sans milestone');
  });

  it('keeps a closed current milestone among the choices, and says why the milestone was not changed on a 422', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { repository: 'acme/web', milestone: v0 })];
      kanban.milestoneLists.set('acme/web', { milestones: [v1, v0], state: 'fresh' });
    });
    const audit = await open('Audit');
    expect([...cardSelect(audit, 'Milestone').options].map((o) => o.text)).toEqual(['Sans milestone', 'v1', 'v0']);
    expect(cardSelect(audit, 'Milestone').value).toBe('6');
    kanban.writeError = new GatewayRejectedError(422, 'milestone_unknown');

    await pick(cardSelect(audit, 'Milestone'), '7');

    expect(text(card('Audit').querySelector('.milestone'))).toBe('v0');
    expect(text(card('Audit').querySelector('[role="alert"]'))).toBe(planFailure('milestone', 'milestone-unknown', 'v0'));
  });

  it('says why no milestone is offered: no repository, or milestones that cannot be read', async () => {
    await mount(() => {
      gateway.items = [item('Audit'), item('Badge', { repository: 'acme/web' })];
      kanban.milestoneLists.set('acme/web', new GatewayUnreachableError());
    });
    const audit = await open('Audit');
    expect([...audit.querySelectorAll('label')].map((l) => text(l))).not.toContain('Milestone');
    expect(text(audit.querySelector('.plan-note'))).toBe(NO_REPOSITORY_MILESTONES);

    const badge = await open('Badge');
    expect(text(badge.querySelector('.plan-note'))).toBe(milestonesUnread('acme/web'));
    expect(cardSelect(badge, 'Milestone').disabled).toBe(true);
  });

  it('gives the controls of the panel a target of 36 px at least', () => {
    expect(STYLE).toMatch(/input, select, textarea \{[^}]*min-height: 36px/);
    expect(STYLE).toMatch(/\.plan-toggle \{[^}]*min-height: 36px/);
  });
});

describe('The kanban of the page of a client', () => {
  const ACME = (): KanbanItem[] => [
    item('Audit', { client: 'acme', repository: 'acme/web', priority: 'P1' }),
    item('Badge', { client: 'acme', repository: 'acme/api', priority: 'P0' }),
    item('Brief', { client: 'acme', repository: 'acme/api', priority: 'P2' }),
  ];

  it('reads the board of the client alone, whatever client the address names, in lanes by repository', async () => {
    await mount(() => {
      gateway.items = ACME();
    }, { client: 'acme', query: '?owner=acme&client=beta' });
    expect(kanban.calls).toHaveLength(1);
    expect(lastFilter().clients).toEqual(['acme']);
    expect(selectOf('Couloirs').value).toBe('repository');
    expect(lanes().map((l) => text(headingOf(l)))).toEqual(['api 2', 'web 1']);
  });

  it('shows no client filter, no saved view and no « Nouvelle idée » of its own, and keeps the priority and milestone filters', async () => {
    await mount(() => {
      gateway.items = ACME();
    }, { client: 'acme', query: '?owner=acme' });
    expect(root.querySelector('[aria-label="Clients sélectionnés"]')?.closest('[hidden]')).not.toBeNull();
    expect([...root.querySelectorAll('label')].filter((l) => !l.closest('[hidden]')).map((l) => text(l))).not.toContain('Ajouter un client');
    expect(buttonOf(root, 'Enregistrer comme vue')?.closest('[hidden]')).not.toBeNull();
    expect([...root.querySelectorAll('a')].some((a) => text(a) === 'Nouvelle idée' && a.closest('[hidden]') === null)).toBe(false);
    expect(buttonOf(root, 'P0')).toBeDefined();
    expect(selectOf('Milestone')).toBeDefined();
    expect([...selectOf('Couloirs').options].map((o) => o.text)).toEqual(['Par dépôt', 'Par milestone', 'Aucun']);
  });

  it('keeps the owner in the address when the lanes or a priority change, and writes « Aucun » for a reload', async () => {
    await mount(() => {
      gateway.items = ACME();
    }, { client: 'acme', query: '?owner=acme' });
    await choose('Couloirs', 'milestone');
    expect(query()).toBe('?owner=acme&lanes=milestone');
    await choose('Couloirs', 'none');
    expect(query()).toBe('?owner=acme&lanes=none');
    await click(root, 'P0');
    expect(query()).toBe('?owner=acme&priority=P0&lanes=none');
    expect(lastFilter()).toEqual({ clients: ['acme'], repositories: [], priorities: ['P0'], milestone: null });
  });

  it('reads « Aucun » back from the address', async () => {
    await mount(() => {
      gateway.items = ACME();
    }, { client: 'acme', query: '?owner=acme&lanes=none' });
    expect(selectOf('Couloirs').value).toBe('none');
    expect(lanes()).toHaveLength(0);
  });
});

describe('« Préparer le dépôt » on the kanban', () => {
  const readinessOf = (repository: string, ready: boolean): Readiness => ({
    repository, branch: 'main', ready,
    checks: [
      { id: 'factory_runtime', ok: ready, detail: 'x', manual: false },
      { id: 'runtime_image', ok: ready, detail: 'x', manual: false },
      { id: 'openspec', ok: true, detail: 'x', manual: false },
      { id: 'languages', ok: true, detail: 'x', manual: false },
      { id: 'gitignore', ok: true, detail: 'x', manual: false },
    ],
    proposal: ready ? [] : [{ path: '.awf/factory.json', action: 'create', summary: 'y' }],
  });
  const preparations = (notReady: readonly string[]) =>
    configurePreparation(new RepositoryPreparation({
      readiness: (repository) => of(readinessOf(repository, !notReady.includes(repository))),
      prepare: () => of({ branch: 'main', commit: 'c0ffee' }),
    }));
  const settle = () => new Promise((r) => setTimeout(r, 0));
  const preparationIn = (node: ParentNode) => node.querySelector('nexus-repository-preparation');

  it('says on each repository lane of a client whether the repository is ready for the cycle', async () => {
    preparations(['acme/api']);
    await mount(() => {
      gateway.items = [item('Audit', { client: 'acme', repository: 'acme/web' }), item('Badge', { client: 'acme', repository: 'acme/api' })];
    }, { client: 'acme', query: '?owner=acme' });
    await settle();
    const lines = lanes().map((l) => text(preparationIn(l)?.shadowRoot));
    expect(lines).toEqual(['✕ 2 prérequis manquants · Préparer le dépôt', '✓ Prêt pour le cycle']);
  });

  it('offers « Préparer le dépôt » beside a launching action of a repository not ready, and nothing on a ready one', async () => {
    preparations(['acme/api']);
    await mount(() => {
      gateway.items = [item('Audit', { change: 'feat-audit', repository: 'acme/web' }), item('Badge', { change: 'feat-badge', repository: 'acme/api' })];
    });
    await settle();
    expect((preparationIn(card('Badge')) as HTMLElement).hidden).toBe(false);
    expect((preparationIn(card('Audit')) as HTMLElement).hidden).toBe(true);
  });

  it('offers « Préparer le dépôt » after a launch refused for the runtime of the repository', async () => {
    preparations([]);
    const refusal = { code: 'factory_runtime_missing', title: "Le dépôt « acme/web » n'a pas de fichier .awf/factory.json", hint: 'Ajoutez-le.' };
    await mount(() => {
      gateway.items = [item('Audit', { change: 'feat-audit', repository: 'acme/web' })];
      gateway.startError = new GatewayRejectedError(502, 'run_not_started', refusal);
    });
    await click(card('Audit'), 'Rédiger le change');
    await settle();
    const el = [...card('Audit').querySelectorAll('nexus-repository-preparation')].find((e) => e.getAttribute('mode') === 'button');
    expect(el).toBeDefined();
    expect(text(el!.shadowRoot)).toBe('Préparer le dépôt');
  });

  it('reads the board again once a preparation is committed', async () => {
    preparations([]);
    await mount(() => {
      gateway.items = [item('Audit', { change: 'feat-audit', repository: 'acme/web' })];
    });
    const reads = gateway.reads;
    preparationIn(card('Audit'))!.dispatchEvent(new CustomEvent('nexus-repository-prepared', { detail: 'acme/web', bubbles: true, composed: true }));
    await afterDebounce();
    expect(gateway.reads).toBeGreaterThan(reads);
  });
});

describe('The progress of the active run of a card', () => {
  const STARTED = new Date('2026-11-25T09:50:00Z');
  const applying = (over: Partial<RunProgress> = {}): RunProgress => ({
    workflow: 'openspec-tdd/flow-apply', currentStep: 'test', stepsDone: 2, stepsTotal: 6, startedAt: STARTED, ...over,
  });
  const mountRunning = (progress: RunProgress, tasks: { done: number; total: number } | null = { done: 5, total: 12 }) =>
    mount(() => {
      gateway.items = [item('Export CSV', { status: 'ready', runs: ['run-1'], progress: known({ accepted: 'main', tasks }) })];
      runs.statuses.set('run-1', 'running');
      progresses.set('run-1', progress);
    });
  const bar = (scope: Element, name: string): HTMLElement | undefined =>
    [...scope.querySelectorAll<HTMLElement>('[role="progressbar"]')].find((b) => b.getAttribute('aria-label') === name);

  it('reads the workflow, the step X of Y, its name and how long it runs, with a bar of the steps', async () => {
    await mountRunning(applying());
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain('Réalisation des tâches · étape 3 sur 6 : test · depuis 10 min');
    const steps = bar(c, 'Étapes du run');
    expect(steps, 'the bar of the steps').toBeDefined();
    expect(steps!.getAttribute('aria-valuenow')).toBe('2');
    expect(steps!.getAttribute('aria-valuemin')).toBe('0');
    expect(steps!.getAttribute('aria-valuemax')).toBe('6');
    expect(steps!.getAttribute('aria-valuetext')).toBe('2 étapes terminées sur 6');
  });

  it('reads « 5 tâches sur 12 » with a bar of the tasks of tasks.md', async () => {
    await mountRunning(applying());
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain('5 tâches sur 12');
    const tasks = bar(c, 'Tâches de tasks.md');
    expect(tasks?.getAttribute('aria-valuenow')).toBe('5');
    expect(tasks?.getAttribute('aria-valuemax')).toBe('12');
    expect(tasks?.getAttribute('aria-valuetext')).toBe('5 tâches sur 12');
  });

  it('reads « étape : <nom> » without a bar of the steps when the total is unknown, and the raw name of an unknown workflow', async () => {
    await mountRunning(applying({ workflow: 'acme/deploy', stepsTotal: null }), null);
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain('acme/deploy · étape : test · depuis 10 min');
    expect(c.querySelector('[role="progressbar"]')).toBeNull();
  });

  it('reads « depuis moins d\'une minute » for a run that just started, then the minutes a minute later without reading the board', async () => {
    // jsdom paints its frames with timers: the ticker of the page is caught, not faked
    const ticks: (() => void)[] = [];
    const setInterval = window.setInterval.bind(window);
    vi.spyOn(window, 'setInterval').mockImplementation(((handler: () => void, ms?: number) => {
      if (ms === 60_000) ticks.push(handler);
      return setInterval(handler, ms);
    }) as typeof window.setInterval);
    await mountRunning(applying({ startedAt: new Date('2026-11-25T09:59:30Z') }));
    const c = card('Export CSV', column('in-progress'));
    expect(text(c)).toContain("depuis moins d'une minute");
    expect(ticks, 'a ticker of one minute').toHaveLength(1);
    const reads = gateway.reads;
    clock.at = new Date('2026-11-25T10:02:00Z');
    ticks[0]!();
    expect(text(c)).toContain('depuis 2 min');
    expect(gateway.reads).toBe(reads);
  });

  it('applies a step event to its card in place, keeps the focus, and reads the board once for a burst', async () => {
    await mountRunning(applying());
    const c = card('Export CSV', column('in-progress'));
    const link = c.querySelector<HTMLAnchorElement>('a[href="runs/run-1"]');
    expect(link, 'the link to the run').not.toBeNull();
    link!.focus();
    const reads = gateway.reads;
    gateway.hold = true; // what the card shows comes from the events alone

    feed.next({ type: 'step', runId: 'run-1', step: 'test', status: 'completed' });
    feed.next({ type: 'step', runId: 'run-1', step: 'review', status: 'running' });
    feed.next({ type: 'step', runId: 'run-9', step: 'other', status: 'running' });
    await settle();

    expect(card('Export CSV', column('in-progress'))).toBe(c);
    expect(text(c)).toContain('étape 4 sur 6 : review');
    expect(bar(c, 'Étapes du run')?.getAttribute('aria-valuenow')).toBe('3');
    expect(root.activeElement?.getAttribute('href')).toBe('runs/run-1');
    expect(gateway.reads - reads).toBe(1);
  });
});
