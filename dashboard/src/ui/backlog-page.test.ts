// @vitest-environment jsdom
// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The helper `plain` below is written with escapes; the expected strings use plain spaces.
import { NEVER, of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BudgetGateway } from '../application/budget';
import type { CostsGateway } from '../application/costs';
import { BacklogBoard, type BacklogEvent, type BacklogGateway, type DraftSpec, type Idea } from '../application/backlog';
import { GatewayRejectedError, RunNotFoundError } from '../application/errors';
import type { Clock, RunList, RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { FollowRun, ShowRuns } from '../application/usecases';
import type { BacklogItem } from '../domain/backlog';
import type { BudgetEntry, BudgetReading, CapReading } from '../domain/budget';
import type { Cost, MonthCosts } from '../domain/costs';
import type { Run, RunStatus } from '../domain/run';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureBudget } from './budget-services';
import { configureCosts } from './costs-services';
import { configureRequests } from './requests-services';
import { CHANGE_UNTYPED, UNTYPED_NAME } from './backlog-messages';
import { configure } from './services';
import { ACTION_ICON } from './labels';
import { configureRepositories } from './repositories-services';
import { RepositoryCatalog } from '../application/repositories';
import type { ForgeRepository } from '../domain/repositories';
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
let S: typeof import('./backlog-services');
const SERVICES = './backlog-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./backlog-services');
});

const item = (id: string, over: Partial<BacklogItem> = {}): BacklogItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'susan', change: `feat-${id.toLowerCase().replace(/ /g, '-')}`,
  status: 'backlog', blocked: false, runs: [], progress: null, stoppedForBudget: false, ...over,
});

const run = (id: string, status: RunStatus): Run => ({
  id, workflow: 'openspec-tdd/flow-propose', project: 'susan', workflowReadable: false, status,
  startedAt: new Date('2026-11-24T10:00:00Z'), finishedAt: null, steps: [],
});

class FakeBacklog implements BacklogGateway {
  getGate = () => of({ gated: false, events: [] });
  items: BacklogItem[] = [];
  reads = 0;
  confirmError: Error | null = null;
  startError: Error | null = null;
  created: Idea[] = [];
  confirmed: string[] = [];
  started: [string, DraftSpec][] = [];
  nextRun = 'run-9';

  list = (): Observable<readonly BacklogItem[]> => {
    this.reads++;
    return of([...this.items]);
  };

  create = (idea: Idea): Observable<BacklogItem> => {
    this.created.push(idea);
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
  source = (): Observable<never> => NEVER;
  get = (id: string): Observable<Run> => {
    const status = this.statuses.get(id);
    return status === undefined ? throwError(() => new RunNotFoundError(id)) : of(run(id, status));
  };
}

/** Cost of an item: 1,20 € of model, 0,04 € of priced cluster, 182 000 tokens, over `runs` runs. */
const itemCost = (runs: number): Cost => ({
  models: [{ model: 'claude-sonnet-5-5', label: 'Sonnet 5.5', tokens: 182_000, amountMicros: 1_200_000, estimated: false }],
  modelMicros: 1_200_000,
  cluster: { status: 'priced', amountMicros: 40_000, ongoing: false },
  totalMicros: 1_240_000,
  tokens: 182_000,
  unpricedTokens: 0,
  estimated: false,
  runs,
});

class InMemoryCosts implements CostsGateway {
  readonly items = new Map<string, Cost>();
  readonly askedItems: string[] = [];
  run = (): Observable<Cost> => NEVER;
  item = (id: string): Observable<Cost> => {
    this.askedItems.push(id);
    return of(this.items.get(id) ?? { ...itemCost(0), models: [], modelMicros: 0, totalMicros: 0, tokens: 0, cluster: { status: 'priced', amountMicros: 0, ongoing: false } });
  };
  month = (): Observable<MonthCosts> => NEVER;
}

class FakeClock implements Clock {
  at = new Date('2026-11-24T10:00:00Z');
  now = (): Date => this.at;
  advance(ms: number): void {
    this.at = new Date(this.at.getTime() + ms);
  }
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

let gateway: FakeBacklog;
let runs: FakeRuns;
let costs: InMemoryCosts;
let budgets: InMemoryBudgets;
let clock: FakeClock;
let board: BacklogBoard;
let feed: Subject<BacklogEvent>;
let root: ShadowRoot;
let forgeRepos: ForgeRepository[];
let reposFail: boolean;

const forgeRepo = (fullName: string, project: string | null = null): ForgeRepository => ({
  fullName, owner: fullName.split('/')[0]!, name: fullName.split('/')[1]!, private: false, archived: false, mirror: false, empty: false, project,
});

/** Doubles of every service that the shell and the page read: runs, sources, realtime connection, requests, backlog. */
function configureDoubles(setup: () => void): void {
  const shellRuns: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  configure({
    showRuns: new ShowRuns(shellRuns, runFeed, runRequests), followRun: new FollowRun(shellRuns, runFeed, runRequests),
    clock: { now: () => clock.now() }, realtime: connection,
  });
  configureRequests(new RequestsBoard({ listOpen: () => of([]), answer: () => NEVER, resume: () => NEVER }), { changes: () => NEVER });
  gateway = new FakeBacklog();
  runs = new FakeRuns();
  clock = new FakeClock();
  costs = new InMemoryCosts();
  configureCosts(costs, clock);
  forgeRepos = [forgeRepo('acme/api'), forgeRepo('heysusan/susan-dev', 'susan')];
  reposFail = false;
  budgets = new InMemoryBudgets();
  configureBudget(budgets);
  setup();
  configureRepositories(new RepositoryCatalog({ all: () => (reposFail ? throwError(() => new GatewayRejectedError(500, null)) : of(forgeRepos)) }));
  board = new BacklogBoard(gateway, runs, clock);
  feed = new Subject<BacklogEvent>();
  S.configureBacklog(board, { changes: () => feed });
}

/** Mounts the page in its shell, as `backlog.html` does, with the attributes of `<html>` that the server writes. */
async function mount(setup: () => void = () => undefined, html: { localWrites?: string } = {}): Promise<void> {
  document.documentElement.dataset['localWrites'] = html.localWrites ?? 'true';
  configureDoubles(setup);
  document.body.innerHTML = '<nexus-shell current="backlog"><main id="contenu" tabindex="-1"><nexus-backlog-page></nexus-backlog-page></main></nexus-shell>';
  const page = document.body.querySelector('nexus-backlog-page')!;
  expect(page.shadowRoot, 'the shadow root of <nexus-backlog-page>').not.toBeNull();
  root = page.shadowRoot!;
  await settle();
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
});

const text = (node: Node | null | undefined): string => (node?.textContent ?? '').replace(/\s+/g, ' ').trim();
/** Text without the variation selector U+FE0E that some glyphs carry. */
const bare = (s: string): string => s.replace(/\uFE0E/g, '');
/** Text with U+202F and U+00A0 (written by Intl) and runs of spaces turned into one space. */
const plain = (s: string | null | undefined): string => (s ?? '').replace(/[\u202F\u00A0]/g, ' ').replace(/\s+/g, ' ').trim();
/** Text with U+202F and U+00A0 (written by Intl.NumberFormat) and runs of spaces turned into one space. */
const norm = (s: string | null | undefined): string => (s ?? '').replace(/[\u202f\u00a0\s]+/g, ' ').trim();

/** The cards of the items: an `article` that holds an item title. The form « Nouvelle idée » sits in a section, not in one. */
const cards = (): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('article')];
const card = (title: string): HTMLElement => {
  const found = cards().find((a) => text(a).includes(title));
  expect(found, `the card of « ${title} »`).toBeDefined();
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

/** The element labelled `name` inside `scope`: a `dd` after its `dt`, or an element with `aria-label` or `aria-labelledby`. */
function labelled(scope: HTMLElement, name: string): HTMLElement {
  const byLabel = [...scope.querySelectorAll<HTMLElement>('[aria-label]')].find((e) => e.getAttribute('aria-label') === name);
  if (byLabel) return byLabel;
  const byRef = [...scope.querySelectorAll<HTMLElement>('[aria-labelledby]')].find((e) =>
    (e.getAttribute('aria-labelledby') ?? '').split(/\s+/).some((id) => text(root.getElementById(id)) === name),
  );
  if (byRef) return byRef;
  const dt = [...scope.querySelectorAll<HTMLElement>('dt')].find((e) => text(e) === name);
  const dd = dt?.nextElementSibling;
  expect(dd?.tagName, `the element labelled « ${name} »`).toBe('DD');
  return dd as HTMLElement;
}

/** The labelled status: its glyph sits in an `aria-hidden` node, its label outside it. */
function expectStatus(scope: HTMLElement, glyph: string, label: string): void {
  expect(bare(text(scope))).toContain(`${bare(glyph)} ${label}`);
  const hidden = [...scope.querySelectorAll('[aria-hidden="true"]')].find((e) => bare(text(e)) === bare(glyph));
  expect(hidden, `the hidden glyph ${glyph}`).toBeDefined();
  expect(text(hidden)).not.toContain(label);
}

/** The form field whose visible label reads `name`. */
function field<T extends HTMLElement = HTMLInputElement>(name: string): T {
  const label = [...root.querySelectorAll<HTMLLabelElement>('label')].find((l) => text(l) === name || text(l).startsWith(`${name} `));
  expect(label, `the label « ${name} »`).toBeDefined();
  const control = label!.htmlFor ? root.getElementById(label!.htmlFor) : label!.querySelector('input, textarea, select');
  expect(control, `the field of « ${name} »`).not.toBeNull();
  return control as T;
}
const fill = (name: string, value: string): void => {
  const input = field<HTMLInputElement | HTMLTextAreaElement>(name);
  input.value = value;
  input.dispatchEvent(new Event('input', { bubbles: true }));
};
const submitIdea = async (): Promise<void> => {
  const form = root.querySelector('form');
  expect(form, 'the form « Nouvelle idée »').not.toBeNull();
  form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
};
/** The values that the suggestion list of a field offers, read in the same shadow root. */
const suggestions = (input: HTMLElement): string[] => {
  const id = input.getAttribute('list');
  expect(id, 'the list attribute of the field').not.toBeNull();
  const list = root.getElementById(id!);
  expect(list?.tagName, 'the datalist of the field').toBe('DATALIST');
  return [...list!.querySelectorAll('option')].map((o) => o.getAttribute('value') ?? '');
};
/** The error message of a field, reached through its `aria-describedby`. */
const errorOf = (input: HTMLElement): string => {
  const ids = (input.getAttribute('aria-describedby') ?? '').split(/\s+/).filter(Boolean);
  return ids.map((id) => text(root.getElementById(id))).join(' ');
};

describe('<nexus-backlog-page>', () => {
  it('lists the cards by priority then title (Order of the cards)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { priority: 'P2' }), item('Audit', { priority: 'P0' }), item('Badge', { priority: 'P2' })];
    });
    const read = cards().map((c) => ['Audit', 'Badge', 'Export CSV'].find((t) => text(c).includes(t)));
    expect(read).toEqual(['Audit', 'Badge', 'Export CSV']);
  });

  it('shows the item status and the run status in two labelled places (Item status and run status apart)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV', { runs: ['run-1'] })];
      runs.statuses.set('run-1', 'running');
    });
    const c = card('Export CSV');
    const itemStatus = labelled(c, "Statut de l'idée");
    const lastRun = labelled(c, 'Dernier run');
    expect(itemStatus).not.toBe(lastRun);
    expect(itemStatus.contains(lastRun)).toBe(false);
    expect(lastRun.contains(itemStatus)).toBe(false);
    expectStatus(itemStatus, '○', 'Idée');
    expect(text(lastRun)).toContain('En cours');
  });

  it('reads « ● Prêt » with the glyph hidden from assistive technologies (Card of a confirmed item)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { status: 'ready' })];
    });
    expectStatus(labelled(card('Audit'), "Statut de l'idée"), '●', 'Prêt');
  });

  it('shows « ○ Idée » and « ⊘ Bloqué » on a blocked item (Blocked item)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { blocked: true })];
    });
    const c = card('Audit');
    expectStatus(labelled(c, "Statut de l'idée"), '○', 'Idée');
    expect(text(c)).toContain('⊘ Bloqué');
  });

  it('offers « Projet » as a required text field that suggests every repository of the forge, and « Priorité » at P2', async () => {
    await mount();
    const project = field('Projet');
    expect(project.tagName).toBe('INPUT');
    expect(project.getAttribute('type')).toBe('text');
    expect(project.hasAttribute('required')).toBe(true);
    expect(suggestions(project)).toEqual(['acme/api', 'heysusan/susan-dev']);
    expect(field<HTMLSelectElement>('Priorité').value).toBe('P2');
  });

  it('creates no item for a name that no repository of the forge carries, and says how to choose one', async () => {
    await mount();
    fill('Titre', 'Export CSV des runs');
    fill('Projet', 'susan');
    await submitIdea();

    expect(gateway.created).toEqual([]);
    const project = field('Projet');
    expect(project.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(project)).toMatch(/Choisissez un dépôt dans la liste/);
  });

  it('stores the repository as listed by the forge, whatever the case typed', async () => {
    await mount();
    fill('Titre', 'Export CSV des runs');
    fill('Projet', 'ACME/Api');
    await submitIdea();

    expect(gateway.created.map((i) => i.project)).toEqual(['acme/api']);
  });

  it('accepts an owner/repo when the list of the repositories cannot be read, and only that shape', async () => {
    await mount(() => {
      reposFail = true;
    });
    expect(suggestions(field('Projet'))).toEqual([]);
    fill('Titre', 'Export CSV des runs');
    fill('Projet', 'susan');
    await submitIdea();
    expect(gateway.created).toEqual([]);
    expect(errorOf(field('Projet'))).toMatch(/propriétaire\/dépôt/);

    fill('Projet', 'acme/new');
    await submitIdea();
    expect(gateway.created.map((i) => i.project)).toEqual(['acme/new']);
  });

  it('shows a registered project as its repository and an owner/repo as is', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: 'susan' }), item('Badge', { project: 'acme/api' }), item('Flux', { project: 'legacy' })];
    });
    expect(text(labelled(card('Audit'), 'Projet'))).toBe('heysusan/susan-dev');
    expect(text(labelled(card('Badge'), 'Projet'))).toBe('acme/api');
    expect(text(labelled(card('Flux'), 'Projet'))).toBe('legacy');
  });

  it('offers « Prêt » and « Rédiger le change » on an owner/repo without cluster project (Repository not yet a project)', async () => {
    await mount(() => {
      gateway.items = [item('Badge', { project: 'acme/api' })];
    });

    const c = card('Badge');
    expect(offers(c, 'Prêt')).toBe(true);
    expect(offers(c, 'Rédiger le change')).toBe(true);
    const actions = [...c.querySelectorAll('.actions button')];
    actions.forEach(expectIconFirst);
    expect(actions.map((b) => b.querySelector('.pos-btn-icon')!.innerHTML)).toEqual([parsed(ACTION_ICON.confirm), parsed(ACTION_ICON.draft)]);
    expect(text(c)).not.toContain('uniquement');
    expect(text(c)).not.toContain("n'a pas de projet");
  });

  it('creates a Task from the form and shows its card without a reload (Idea captured)', async () => {
    await mount();
    fill('Titre', 'Export CSV des runs');
    expect(field('Nom du change').value).toBe('feat-export-csv-des-runs');
    fill('Projet', 'heysusan/susan-dev');
    await submitIdea();

    expect(gateway.created).toEqual([{ title: 'Export CSV des runs', description: '', project: 'heysusan/susan-dev', priority: 'P2', change: 'feat-export-csv-des-runs' }]);
    expectStatus(labelled(card('Export CSV des runs'), "Statut de l'idée"), '○', 'Idée');
  });

  it('creates no item without a title and marks the field with a message that names it (Form left incomplete)', async () => {
    await mount();
    fill('Projet', 'susan');
    await submitIdea();

    expect(gateway.created).toEqual([]);
    const title = field('Titre');
    expect(title.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(title)).toMatch(/titre/i);
  });

  it('creates no item without a project and marks the field with a message that names it (Form left incomplete)', async () => {
    await mount();
    fill('Titre', 'Export CSV des runs');
    await submitIdea();

    expect(gateway.created).toEqual([]);
    const project = field('Projet');
    expect(project.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(project)).toMatch(/projet/i);
  });

  it('creates no item when an item not shown already carries the change name (Name already taken)', async () => {
    await mount(() => {
      gateway.items = [item('Started', { status: 'in-progress', change: 'feat-export-csv-des-runs' })];
    });
    fill('Titre', 'Export CSV des runs');
    fill('Projet', 'susan');
    await submitIdea();

    expect(gateway.created).toEqual([]);
    const change = field('Nom du change');
    expect(change.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(change)).toMatch(/déjà/i);
    expect(errorOf(change)).toMatch(/autre nom/i);
  });

  it('creates no item for a change name without a type, and names the accepted types (Name without a type)', async () => {
    await mount();
    fill('Titre', 'Export CSV des runs');
    fill('Projet', 'susan');
    fill('Nom du change', 'export-csv');
    await submitIdea();

    expect(gateway.created).toEqual([]);
    const change = field('Nom du change');
    expect(change.getAttribute('aria-invalid')).toBe('true');
    expect(errorOf(change)).toBe(CHANGE_UNTYPED);
    expect(CHANGE_UNTYPED).toContain('feat-');
    expect(CHANGE_UNTYPED).toContain('test-');
  });

  it('disables « Rédiger le change » on an idea whose change name has no type, and says why (Idea captured before pack 0.11)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { change: 'audit' })];
    });
    const c = card('Audit');
    const draft = [...c.querySelectorAll('button')].find((b) => b.textContent === 'Rédiger le change');
    expect(draft?.disabled).toBe(true);
    expect(text(c)).toContain(UNTYPED_NAME);
    expect(offers(c, 'Prêt')).toBe(true);
  });

  it('shows « ● Prêt » after « Prêt » answered 200, and offers neither « Prêt » nor « Rédiger le change » (Confirmed)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    await click(card('Audit'), 'Prêt');

    expect(gateway.confirmed).toEqual(['Audit']);
    const c = card('Audit');
    expectStatus(labelled(c, "Statut de l'idée"), '●', 'Prêt');
    expect(offers(c, 'Prêt')).toBe(false);
    expect(offers(c, 'Rédiger le change')).toBe(false);
  });

  it('keeps « ○ Idée » on 422 change_not_valid and names /flow:accept (Change not yet valid)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { change: 'audit' })];
      gateway.confirmError = new GatewayRejectedError(422, 'change_not_valid');
    });
    await click(card('Audit'), 'Prêt');

    const c = card('Audit');
    expectStatus(labelled(c, "Statut de l'idée"), '○', 'Idée');
    expect(text(c)).toContain('Le change audit ne passe pas encore la validation');
    expect(text(c)).toContain('/flow:accept');
    expect(text(c)).not.toContain('change_not_valid');
  });

  it('says that nothing was saved when « Prêt » answers 403 cross_site_request', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
      gateway.confirmError = new GatewayRejectedError(403, 'cross_site_request');
    });
    await click(card('Audit'), 'Prêt');

    expect(text(root)).toContain("Le tableau de bord n'a rien enregistré");
    expect(text(root)).toContain('Rechargez la page du tableau de bord');
    expectStatus(labelled(card('Audit'), "Statut de l'idée"), '○', 'Idée');
  });

  it('offers « Prêt » on a card of any project: the server validates the change in its repository', async () => {
    await mount(() => {
      gateway.items = [item('Mirabelle', { project: 'gladia' })];
    });

    expect(offers(card('Mirabelle'), 'Prêt')).toBe(true);
  });

  it('keeps « ○ Idée » on 422 no_forge_repository and says to give the card a repository of the forge', async () => {
    await mount(() => {
      gateway.items = [item('Mirabelle', { project: 'legacy' })];
      gateway.confirmError = new GatewayRejectedError(422, 'no_forge_repository');
    });
    await click(card('Mirabelle'), 'Prêt');

    const c = card('Mirabelle');
    expectStatus(labelled(c, "Statut de l'idée"), '○', 'Idée');
    expect(text(c)).toContain("n'a pas de dépôt sur la forge du cluster");
    expect(text(c)).toContain('propriétaire/dépôt');
    expect(text(c)).not.toContain('no_forge_repository');
  });

  it('sends flow-propose with the change and the idea, then links to the run (Drafting started)', async () => {
    await mount(() => {
      gateway.items = [item('Export CSV des runs', { id: 'item-1', change: 'feat-export-csv-des-runs', description: 'Un fichier par run.' })];
    });
    await click(card('Export CSV des runs'), 'Rédiger le change');

    expect(gateway.started).toEqual([
      ['item-1', { project: 'susan', workflow: 'openspec-tdd/flow-propose', inputs: { change: 'feat-export-csv-des-runs', request: 'Export CSV des runs\n\nUn fichier par run.' } }],
    ]);
    expect(card('Export CSV des runs').querySelector('a[href="runs/run-9"]')).not.toBeNull();
  });

  it('shows the title and the hint of the refusal, and offers « Rédiger le change » again (Operator refusal)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
      gateway.startError = new GatewayRejectedError(502, 'run_not_started', { title: 'Identifiants du projet manquants', hint: 'Créez le fichier forge-token du projet.' });
    });
    await click(card('Audit'), 'Rédiger le change');

    const c = card('Audit');
    expect(text(c)).toContain('Identifiants du projet manquants');
    expect(text(c)).toContain('Créez le fichier forge-token du projet.');
    expect(offers(c, 'Rédiger le change')).toBe(true);
  });

  it('disables « Rédiger le change » on an item without project and says why (Item without a project)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: null })];
    });
    const c = card('Audit');
    const draft = buttonOf(c, 'Rédiger le change');
    expect(draft, 'the button « Rédiger le change »').toBeDefined();
    expect(draft!.disabled).toBe(true);
    expect(text(c)).toMatch(/projet/i);
  });

  it('shows « ▶ En cours » with the link of the run and offers no action (Run in progress)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { runs: ['run-1'] })];
      runs.statuses.set('run-1', 'running');
    });
    const c = card('Audit');
    const lastRun = labelled(c, 'Dernier run');
    expect(bare(text(lastRun))).toContain('▶ En cours');
    expect(lastRun.querySelector('a[href="runs/run-1"]') ?? c.querySelector('a[href="runs/run-1"]')).not.toBeNull();
    expect(offers(c, 'Prêt')).toBe(false);
    expect(offers(c, 'Rédiger le change')).toBe(false);
  });

  it('shows a run launched less than 30 s ago and answered with 404 as pending, without actions (Run not yet listed)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    await click(card('Audit'), 'Rédiger le change');
    clock.advance(29_000);
    await board.refresh();
    await settle();

    const c = card('Audit');
    expect(text(labelled(c, 'Dernier run'))).toContain('○ En attente');
    expect(offers(c, 'Prêt')).toBe(false);
    expect(offers(c, 'Rédiger le change')).toBe(false);
  });

  it('shows « Run introuvable » with its link 30 s after the launch, and offers « Rédiger le change » again (Run still unknown)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    await click(card('Audit'), 'Rédiger le change');
    clock.advance(30_000);
    await board.refresh();
    await settle();

    const c = card('Audit');
    expect(text(labelled(c, 'Dernier run'))).toContain('Run introuvable');
    expect(c.querySelector('a[href="runs/run-9"]')).not.toBeNull();
    expect(offers(c, 'Rédiger le change')).toBe(true);
  });

  it('shows « Run introuvable » after a reload for a last run unknown to the runs API (Run still unknown)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { runs: ['run-4'] })];
    });
    const c = card('Audit');
    expect(text(labelled(c, 'Dernier run'))).toContain('Run introuvable');
    expect(c.querySelector('a[href="runs/run-4"]')).not.toBeNull();
    expect(offers(c, 'Rédiger le change')).toBe(true);
  });

  it('offers « Rédiger le change » on no card and says why with data-local-writes="false" (Page through the cluster ingress)', async () => {
    await mount(() => {
      gateway.items = [item('Audit'), item('Badge')];
    }, { localWrites: 'false' });

    expect(cards()).toHaveLength(2);
    cards().forEach((c) => expect(offers(c, 'Rédiger le change')).toBe(false));
    expect(text(root)).toContain('la connexion Forgejo');
    expect(text(root)).toContain('Ouvrez le tableau de bord sur localhost');
  });

  it('offers « Rédiger le change » on the cards in backlog with data-local-writes="true" (Page on the workstation)', async () => {
    await mount(() => {
      gateway.items = [item('Audit'), item('Badge')];
    });
    cards().forEach((c) => expect(offers(c, 'Rédiger le change')).toBe(true));
    expect(text(root)).not.toContain('Ouvrez le tableau de bord sur localhost');
  });

  it('reads the items once for three feed events within 50 ms (Burst of events)', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    expect(gateway.reads).toBe(1);

    feed.next({ type: 'item' });
    feed.next({ type: 'run', runId: 'run-1' });
    feed.next({ type: 'item' });
    await afterDebounce();

    expect(gateway.reads).toBe(2);
  });

  it('reads « Coût : 1,24 € (modèle 1,20 € · cluster 0,04 €) · 182 k jetons » on the card of an item with runs (Card of an item with runs)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { id: 'item-1', runs: ['run-1'] })];
      runs.statuses.set('run-1', 'completed');
      costs.items.set('item-1', itemCost(1));
    });
    const detail = card('Audit').querySelector('nexus-cost-detail');
    expect(detail, 'the nexus-cost-detail of the card').not.toBeNull();
    expect(detail!.getAttribute('item')).toBe('item-1');
    expect(norm(detail!.shadowRoot?.textContent)).toBe('Coût : 1,24 € (modèle 1,20 € · cluster 0,04 €) · 182 k jetons');
  });

  it('holds no nexus-cost-detail on the card of an item without runs (Card of an item with runs)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { id: 'item-1' })];
    });
    expect(card('Audit').querySelector('nexus-cost-detail')).toBeNull();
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

describe('Budget on the Backlog page', () => {
  it('reads « Plafond atteint » on the gauge of acme over its cap and links to its Budget page (Backlog of a project over its cap)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: 'acme' })];
      budgets.entries = [acmeOver];
    });
    const gauge = gaugeOf('acme');
    expect(plain(gauge.textContent)).toContain('Plafond atteint');
    expect(plain(gauge.textContent)).toContain("52,00 € sur 50,00 € · 104 % · jusqu'au 31 déc.");
    expect(hrefs(gauge)).toContain('/budget?project=acme');
  });

  it('shows the title and hint on the gauge of acme and the figures on the gauge of beta (One unreadable project among several)', async () => {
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

  it('reads « Prêt » with « Arrêté pour budget » and a link to the Budget page on a card stopped for budget (Card of a confirmed item stopped for budget)', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: 'acme', status: 'ready', stoppedForBudget: true })];
      budgets.entries = [acmeOver];
    });
    const c = card('Audit');
    expectStatus(labelled(c, "Statut de l'idée"), '●', 'Prêt');
    expect(bare(text(c))).toContain('⊘ Arrêté pour budget');
    expect(hrefs(c)).toContain('/budget?project=acme');
  });
});

describe('Editing a card of the backlog', () => {
  it('gives a project to an idea without one through « Attribuer un projet », then the form leaves the card', async () => {
    await mount(() => {
      gateway.items = [item('Audit', { project: null })];
    });

    await click(card('Audit'), 'Attribuer');
    expect(text(card('Audit'))).toContain("Saisissez le projet de l'idée");
    expect(gateway.assigned).toEqual([]);

    expect(suggestions(field('Attribuer un projet'))).toEqual(['acme/api', 'heysusan/susan-dev']);
    fill('Attribuer un projet', ' susan ');
    await click(card('Audit'), 'Attribuer');
    expect(gateway.assigned).toEqual([]);
    expect(text(card('Audit'))).toContain('Choisissez un dépôt dans la liste');

    fill('Attribuer un projet', ' acme/api ');
    await click(card('Audit'), 'Attribuer');

    expect(gateway.assigned).toEqual([['Audit', 'acme/api']]);
    expect(text(labelled(card('Audit'), 'Projet'))).toBe('acme/api');
    expect(buttonOf(card('Audit'), 'Attribuer')).toBeUndefined();
  });

  it('offers no project form on an idea that has a project', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    expect(buttonOf(card('Audit'), 'Attribuer')).toBeUndefined();
  });

  it('closes an idea after its confirmation, with the reason, and keeps it on « Garder l’idée »', async () => {
    await mount(() => {
      gateway.items = [item('Audit'), item('Badge')];
    });

    await click(card('Audit'), 'Fermer');
    expect(text(card('Audit'))).toContain('ne s’annule pas');
    await click(card('Audit'), 'Garder l’idée');
    expect(gateway.closed).toEqual([]);
    expect(offers(card('Audit'), 'Fermer')).toBe(true);

    await click(card('Audit'), 'Fermer');
    fill('Raison de la fermeture (facultative)', 'test');
    await click(card('Audit'), 'Confirmer la fermeture');

    expect(gateway.closed).toEqual([['Audit', 'test']]);
    expect(cards().map((c) => text(c.querySelector('h3')))).toEqual(['Badge']);
  });

  it('says what happened when the idea was closed elsewhere', async () => {
    await mount(() => {
      gateway.items = [item('Audit')];
    });
    gateway.editError = new GatewayRejectedError(409, 'item_closed');

    await click(card('Audit'), 'Fermer');
    await click(card('Audit'), 'Confirmer la fermeture');

    expect(text(card('Audit').querySelector('[role="alert"]'))).toContain('déjà fermée');
  });
});
