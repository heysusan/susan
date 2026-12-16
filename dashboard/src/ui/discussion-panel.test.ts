// @vitest-environment jsdom
import { BehaviorSubject, NEVER, of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BacklogEvent, BacklogGateway, DraftSpec, Idea } from '../application/backlog';
import { ChangeBoard, type Estimate } from '../application/board';
import type { CostsGateway } from '../application/costs';
import { GatewayRejectedError, GatewayUnreachableError, RunNotFoundError } from '../application/errors';
import type { RunList, RunsGateway } from '../application/ports';
import { RequestsBoard, type RequestsGateway } from '../application/requests';
import { FollowRun, ShowRuns } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { BacklogItem } from '../domain/backlog';
import type { KanbanItem } from '../domain/kanban';
import { InMemoryKanban } from '../application/in-memory-kanban';
import { RepositoryCatalog } from '../application/repositories';
import { configureRepositories } from './repositories-services';
import type { ChangeProgress } from '../domain/board';
import type { ConversationEntry } from '../domain/conversation';
import type { Run, RunStatus } from '../domain/run';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { SHEET } from './board-page-style';
import { CORRECTIONS_REQUIRED, RESOLVE_HINT } from './board-messages';
import { DiscussionPanel } from './discussion-panel';
import { configureBudget } from './budget-services';
import { configureCosts } from './costs-services';
import { configureRequests } from './requests-services';
import { configureConversation } from './run-conversation';
import { configure } from './services';
import './index';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let S: typeof import('./board-services');
const SERVICES = './board-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./board-services');
});

const known = (over: Partial<Extract<ChangeProgress, { known: true }>> = {}): ChangeProgress => ({
  known: true, draftingBranch: false, accepted: 'none', archived: 'none', tasks: null, draftingBranchUrl: null, changeBranch: null, changeBranchUrl: null, review: null, ...over,
});

const item = (id: string, over: Partial<KanbanItem> = {}): KanbanItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'susan', change: id.toLowerCase().replace(/ /g, '-'),
  status: 'backlog', blocked: false, runs: [], progress: known(), repository: null, client: null, milestone: null, buildBranch: null, ...over,
});

/** A card in « En conception », « Brouillon »: it offers « Traiter les remarques ». */
const DRAFT = item('Export CSV', { id: 'item-1', change: 'export-csv', progress: known({ draftingBranch: true }) });

class InMemoryBacklog implements BacklogGateway {
  getGate = () => of({ gated: false, events: [] });
  items: BacklogItem[] = [];
  reads = 0;
  started: [string, DraftSpec][] = [];
  list = (): Observable<readonly BacklogItem[]> => {
    this.reads++;
    return of([...this.items]);
  };
  create = (idea: Idea): Observable<BacklogItem> => of(item(idea.title));
  confirm = (id: string): Observable<BacklogItem> => of(this.items.find((i) => i.id === id) as BacklogItem);
  assignProject = (id: string): Observable<BacklogItem> => of(this.items.find((i) => i.id === id) as BacklogItem);
  close = (id: string): Observable<BacklogItem> => of(this.items.find((i) => i.id === id) as BacklogItem);
  /** The merge route is not read by this page: it never answers. */
  merge = (_id: string): Observable<string> => new Subject<string>();

  start = (id: string, spec: DraftSpec): Observable<string> => {
    this.started.push([id, spec]);
    return of('run-9');
  };
}

/** A card in « En attente de votre réponse »: its last run, `run-1`, is completed and asks a question. */
const AWAITING = item('Audit', { id: 'item-3', status: 'awaiting-answer', runs: ['run-1'], progress: known({ accepted: 'main' }) });

const run = (id: string, status: RunStatus): Run => ({
  id, workflow: 'openspec-tdd/flow-apply', project: 'susan', workflowReadable: false, status,
  startedAt: new Date('2026-11-25T09:00:00Z'), finishedAt: null, steps: [],
});

class InMemoryRuns implements RunsGateway {
  statuses = new Map<string, RunStatus>([['run-1', 'completed']]);
  list = (): Observable<RunList> => of({ runs: [], total: 0 });
  source = (): Observable<never> => NEVER;
  get = (id: string): Observable<Run> => {
    const status = this.statuses.get(id);
    return status === undefined ? throwError(() => new RunNotFoundError(id)) : of(run(id, status));
  };
}

const FORMAT = 'Quel format ?';
const AUDIENCE = 'Pour quel public ?';
const question = (over: Partial<ConversationEntry> = {}): ConversationEntry => ({
  kind: 'question', request: 'r1/check', sequence: 1, text: FORMAT, at: new Date('2026-11-25T09:30:00Z'), options: ['CSV', 'JSON'], ...over,
});
const answerOf = (text: string, request = 'r1/check'): ConversationEntry => ({
  kind: 'answer', request, sequence: 1, text, at: new Date('2026-11-25T09:40:00Z'), options: [],
});

/** The conversation gateway of the run page: one read per call, of the entries held now. */
class FakeConversations {
  entries: ConversationEntry[] = [question()];
  reads: string[] = [];
  conversation = (runId: string): Observable<readonly ConversationEntry[]> => {
    this.reads.push(runId);
    return of([...this.entries]);
  };
}

const request = (id: string, over: Partial<AgentRequest> = {}): AgentRequest => ({
  id, itemId: 'item-3', runId: 'run-1', kind: 'decision', question: FORMAT, options: ['CSV', 'JSON'], recommended: null,
  resumeStep: 'check', sequence: 1, state: 'open', response: null, deadline: new Date('2026-11-26T10:00:00Z'), overdue: false, ...over,
});

/** The gateway of « À traiter par vous »: each answer is one `POST /requests/{id}/answer`, recorded in the conversation. */
class FakeRequests implements RequestsGateway {
  sent: [string, string][] = [];
  outcome: 'answered' | 'already-answered' | 'unreachable' = 'answered';
  constructor(private readonly conversations: FakeConversations) {}
  listOpen = (): Observable<readonly AgentRequest[]> => of([request('r1/check')]);
  resume = (): Observable<void> => of(undefined);
  answer = (id: string, text: string): Observable<AgentRequest> => {
    this.sent.push([id, text]);
    switch (this.outcome) {
      case 'unreachable':
        return throwError(() => new GatewayUnreachableError());
      case 'already-answered':
        return throwError(() => new GatewayRejectedError(409, 'request_already_answered'));
      case 'answered':
        this.conversations.entries.push(answerOf(text, id));
        return of(request(id, { state: 'answered', response: text }));
    }
  };
}

const estimates = { estimate: (): Observable<Estimate> => of({ runs: 0, median: null }) };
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
/** history.back() traverses in a later task under jsdom. */
const closed = async () => {
  await new Promise((r) => setTimeout(r, 20));
  await settle();
};
const afterDebounce = async () => {
  await new Promise((r) => setTimeout(r, 120));
  await settle();
};

class FakeEventSource implements EventSourceLike {
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(readonly url: string) {}
  addEventListener(): void {}
  close(): void {}
}

let gateway: InMemoryBacklog;
let conversations: FakeConversations;
let requests: FakeRequests;
let requestEvents: Subject<void>;
let root: ShadowRoot;

/** Mounts the board in its shell at `address`, as `board.html` does, with local writes. */
async function mount(items: KanbanItem[], address = '/board', setup: () => void = () => undefined): Promise<void> {
  history.replaceState(null, '', address);
  document.documentElement.dataset['localWrites'] = 'true';
  const shellRuns: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  const clock = { now: () => new Date('2026-11-25T10:00:00Z') };
  configure({
    showRuns: new ShowRuns(shellRuns, runFeed, runRequests), followRun: new FollowRun(shellRuns, runFeed, runRequests),
    clock, realtime: connection,
  });
  conversations = new FakeConversations();
  requests = new FakeRequests(conversations);
  requestEvents = new Subject<void>();
  setup();
  configureRequests(new RequestsBoard(requests), { changes: () => requestEvents.asObservable() });
  configureConversation(conversations);
  configureCosts(noCosts, clock);
  gateway = new InMemoryBacklog();
  gateway.items = items;
  const runs = new InMemoryRuns();
  const kanban = new InMemoryKanban(gateway.list, (id) => runs.statuses.get(id) ?? null, () => null, () => null);
  configureRepositories(new RepositoryCatalog({ all: () => of([]) }));
  const board = new ChangeBoard(gateway, kanban, estimates, clock);
  S.configureBoard(board, { changes: () => new Subject<BacklogEvent>() }, { visible$: new BehaviorSubject<boolean>(false) });
  configureBudget({ list: () => of([]), get: () => NEVER, setCaps: () => NEVER });
  document.body.innerHTML = '<nexus-shell current="board"><main id="contenu" tabindex="-1"><nexus-board-page></nexus-board-page></main></nexus-shell>';
  const page = document.body.querySelector('nexus-board-page')!;
  expect(page.shadowRoot, 'the shadow root of <nexus-board-page>').not.toBeNull();
  root = page.shadowRoot!;
  await afterDebounce();
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
  history.replaceState(null, '', '/');
});

const text = (node: Node | null | undefined): string => (node?.textContent ?? '').replace(/\s+/g, ' ').trim();
const address = (): string => location.pathname + location.search;

/** Every element of `scope` that matches `selector`, inside nested shadow roots too. */
function deepAll<E extends Element>(scope: ParentNode, selector: string): E[] {
  const found: E[] = [...scope.querySelectorAll<E>(selector)];
  scope.querySelectorAll('*').forEach((e) => {
    if (e.shadowRoot !== null) found.push(...deepAll<E>(e.shadowRoot, selector));
  });
  return found;
}
/** The element that holds the focus, through the shadow roots. */
function focused(): Element | null {
  let active = document.activeElement;
  while (active?.shadowRoot?.activeElement) active = active.shadowRoot.activeElement;
  return active;
}
/** The discussion panel of the board, or undefined. */
const panelOrNone = (): HTMLElement | undefined => deepAll<HTMLElement>(root, '[role="dialog"]')[0];
const panel = (): HTMLElement => {
  const found = panelOrNone();
  expect(found, 'the discussion panel ([role="dialog"])').toBeDefined();
  return found!;
};
const card = (title: string): HTMLElement => {
  const found = [...root.querySelectorAll<HTMLElement>('article')].find((a) => text(a.querySelector('h4')) === title);
  expect(found, `the card of « ${title} »`).toBeDefined();
  return found!;
};
const buttonOf = (scope: ParentNode, label: string): HTMLButtonElement | undefined =>
  deepAll<HTMLButtonElement>(scope, 'button').find((b) => text(b) === label);
const click = async (scope: ParentNode, label: string): Promise<void> => {
  const b = buttonOf(scope, label);
  expect(b, `the button « ${label} »`).toBeDefined();
  b!.click();
  await settle();
};
/** The form field of `scope` whose visible label reads `name`. */
function field(scope: HTMLElement, name: string): HTMLInputElement | HTMLTextAreaElement {
  const label = deepAll<HTMLLabelElement>(scope, 'label').find((l) => text(l) === name || text(l).startsWith(`${name} `));
  expect(label, `the label « ${name} »`).toBeDefined();
  const control = label!.htmlFor ? (label!.getRootNode() as ShadowRoot).getElementById(label!.htmlFor) : label!.querySelector('input, textarea');
  expect(control, `the field of « ${name} »`).not.toBeNull();
  return control as HTMLInputElement | HTMLTextAreaElement;
}
/** The controls of the panel that Tab reaches, in the order of the document. */
const controls = (scope: HTMLElement): HTMLElement[] =>
  deepAll<HTMLElement>(scope, 'button, input, textarea, select, a[href], [tabindex]:not([tabindex="-1"])').filter(
    (e) => !(e as HTMLButtonElement).disabled && e.closest('[hidden]') === null,
  );
const press = (target: Element, key: string, init: KeyboardEventInit = {}): KeyboardEvent => {
  const event = new KeyboardEvent('keydown', { key, bubbles: true, composed: true, cancelable: true, ...init });
  target.dispatchEvent(event);
  return event;
};
/** Opens the panel of the draft card from « Traiter les remarques ». */
const openFromCard = async (): Promise<void> => {
  await mount([DRAFT]);
  await click(card('Export CSV'), 'Traiter les remarques');
};
const opener = (): HTMLElement | null => card('Export CSV').querySelector<HTMLElement>('[data-opens-discussion="item-1"]');

describe('Discussion panel of a card', () => {
  it('opens at /board?discussion=<item id> with the focus on « Corrections à apporter » and no question (Open from « Traiter les remarques »)', async () => {
    await openFromCard();

    expect(address()).toBe('/board?discussion=item-1');
    const p = panel();
    const input = field(p, 'Corrections à apporter');
    expect(focused()).toBe(input);
    expect(deepAll(p, 'fieldset, input[type="radio"]')).toHaveLength(0);
    expect(deepAll<HTMLElement>(card('Export CSV'), 'textarea').filter((t) => t.closest('[role="dialog"]') === null), 'no revision field left in the card').toHaveLength(0);
    expect(gateway.started).toEqual([]);
  });

  it('opens the panel of the card named by ?discussion= once the cards are read (Open from its address)', async () => {
    await mount([DRAFT, item('Audit', { id: 'item-2' })], '/board?discussion=item-1');

    const p = panel();
    expect(text(p)).toContain('Export CSV');
    expect(text(p)).not.toContain('Audit');
    expect(address()).toBe('/board?discussion=item-1');
  });

  it('shows no panel and replaces the address with /board for an unknown item (Open from its address)', async () => {
    await mount([DRAFT], '/board?discussion=nowhere');

    expect(panelOrNone()).toBeUndefined();
    expect(address()).toBe('/board');
  });

  it('shows no panel and replaces the address with /board for a card without a panel mode (Open from its address)', async () => {
    await mount([item('Audit', { id: 'item-2' })], '/board?discussion=item-2');

    expect(panelOrNone()).toBeUndefined();
    expect(address()).toBe('/board');
  });

  it('closes on « Fermer » and the address returns to /board (Close and Back)', async () => {
    await openFromCard();
    await click(panel(), 'Fermer');
    await closed();

    expect(panelOrNone()).toBeUndefined();
    expect(address()).toBe('/board');
  });

  it('closes on Escape and the address returns to /board (Close and Back)', async () => {
    await openFromCard();
    press(field(panel(), 'Corrections à apporter'), 'Escape');
    await closed();

    expect(panelOrNone()).toBeUndefined();
    expect(address()).toBe('/board');
  });

  it('closes on Back of the browser, a popstate without the parameter (Close and Back)', async () => {
    await openFromCard();
    expect(panel()).toBeDefined();
    history.back();
    await closed();

    expect(address()).toBe('/board');
    expect(panelOrNone()).toBeUndefined();
  });

  it('closes a panel opened from its address and replaces the address with /board (Close and Back)', async () => {
    await mount([DRAFT], '/board?discussion=item-1');
    const before = history.length;
    await click(panel(), 'Fermer');

    expect(panelOrNone()).toBeUndefined();
    expect(address()).toBe('/board');
    expect(history.length).toBe(before);
  });

  it('is a modal dialog labelled by its heading (Keyboard and focus)', async () => {
    await openFromCard();
    const p = panel();

    expect(p.getAttribute('aria-modal')).toBe('true');
    const labelledBy = p.getAttribute('aria-labelledby');
    expect(labelledBy, 'aria-labelledby of the panel').toBeTruthy();
    const heading = (p.getRootNode() as ShadowRoot).getElementById(labelledBy!);
    expect(heading, 'the heading that labels the panel').not.toBeNull();
    expect(p.contains(heading)).toBe(true);
    expect(heading!.tagName).toMatch(/^H[1-6]$/);
    expect(text(heading)).toBe('Export CSV');
  });

  it('moves the focus from the last control to the first on Tab, and from the first to the last on Shift+Tab (Keyboard and focus)', async () => {
    await openFromCard();
    const all = controls(panel());
    expect(all.length).toBeGreaterThan(1);
    const first = all[0]!;
    const last = all[all.length - 1]!;

    last.focus();
    const tab = press(last, 'Tab');
    expect(tab.defaultPrevented).toBe(true);
    expect(focused()).toBe(first);

    const back = press(first, 'Tab', { shiftKey: true });
    expect(back.defaultPrevented).toBe(true);
    expect(focused()).toBe(last);
  });

  it('returns the focus to the opening button of the card after Escape (Keyboard and focus)', async () => {
    await openFromCard();
    press(field(panel(), 'Corrections à apporter'), 'Escape');
    await closed();

    expect(panelOrNone()).toBeUndefined();
    const button = opener();
    expect(button, 'the button [data-opens-discussion="item-1"] of the card').not.toBeNull();
    expect(text(button)).toBe('Traiter les remarques');
    expect(focused()).toBe(button);
  });

  it('returns the focus to the opening button of the card after « Fermer » (Keyboard and focus)', async () => {
    await openFromCard();
    await click(panel(), 'Fermer');
    await closed();

    expect(opener(), 'the button [data-opens-discussion="item-1"] of the card').not.toBeNull();
    expect(focused()).toBe(opener());
  });
});

/** Opens the panel of the awaiting card from « Répondre », with the conversation that `setup` gives to its last run. */
const openToAnswer = async (setup: () => void = () => undefined): Promise<HTMLElement> => {
  await mount([AWAITING], '/board', setup);
  await click(card('Audit'), 'Répondre');
  await settle();
  return panel();
};
const freeQuestion = (): void => {
  conversations.entries = [question({ text: AUDIENCE, options: [] })];
};
const submit = async (p: HTMLElement): Promise<void> => {
  await click(p, 'Envoyer la réponse');
  await settle();
};
const write = (control: HTMLInputElement | HTMLTextAreaElement, value: string): void => {
  control.value = value;
  control.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
};
/** The text of the elements named by the aria-describedby of `control`. */
const description = (control: Element): string => {
  const ids = (control.getAttribute('aria-describedby') ?? '').split(/\s+/).filter((i) => i !== '');
  expect(ids.length, 'aria-describedby of the field').toBeGreaterThan(0);
  const scope = control.getRootNode() as ShadowRoot;
  return ids.map((i) => text(scope.getElementById(i))).join(' ');
};

describe('Answer mode of the discussion panel', () => {
  it('shows one radio group « Quel format ? » with CSV and JSON in a fieldset, the focus on it, and starts no run (Open from « Répondre »)', async () => {
    const p = await openToAnswer();

    expect(address()).toBe('/board?discussion=item-3');
    expect(conversations.reads).toContain('run-1');
    const groups = deepAll<HTMLFieldSetElement>(p, 'fieldset');
    expect(groups).toHaveLength(1);
    const group = groups[0]!;
    expect(text(group.querySelector('legend'))).toBe(FORMAT);
    const radios = deepAll<HTMLInputElement>(group, 'input[type="radio"]');
    expect(radios).toHaveLength(2);
    expect(field(p, 'CSV').type).toBe('radio');
    expect(field(p, 'JSON').type).toBe('radio');
    expect(deepAll(p, 'textarea, input:not([type="radio"])'), 'one field only').toHaveLength(0);
    expect(deepAll(p, 'label').some((l) => text(l) === 'Corrections à apporter')).toBe(false);
    expect(group.contains(focused())).toBe(true);
    expect(gateway.started).toEqual([]);
    expect(requests.sent).toEqual([]);
  });

  it('shows one textarea labelled by a question without options, the focus on it (Open from « Répondre »)', async () => {
    const p = await openToAnswer(freeQuestion);

    expect(deepAll(p, 'fieldset, input[type="radio"]')).toHaveLength(0);
    expect(deepAll(p, 'textarea')).toHaveLength(1);
    const input = field(p, AUDIENCE);
    expect(input.tagName).toBe('TEXTAREA');
    expect(focused()).toBe(input);
  });

  it('sends CSV once and shows it as the recorded answer with « Votre réponse est enregistrée. Le run reprend. » (Answer sent)', async () => {
    const p = await openToAnswer();
    (field(p, 'CSV') as HTMLInputElement).click();
    await submit(p);
    await afterDebounce();

    expect(requests.sent).toEqual([['r1/check', 'CSV']]);
    const now = panel();
    expect(text(now)).toContain('Votre réponse est enregistrée. Le run reprend.');
    expect(text(now)).toContain('CSV');
    expect(deepAll(now, 'input[type="radio"], textarea')).toHaveLength(0);
    expect(buttonOf(now, 'Envoyer la réponse')).toBeUndefined();
  });

  it('sends nothing on an empty field, keeps the button enabled and the focus on the field, and names the question (Empty answer)', async () => {
    const p = await openToAnswer(freeQuestion);
    await submit(p);

    expect(requests.sent).toEqual([]);
    const button = buttonOf(panel(), 'Envoyer la réponse');
    expect(button, 'the button « Envoyer la réponse »').toBeDefined();
    expect(button!.disabled).toBe(false);
    const input = field(panel(), AUDIENCE);
    expect(focused()).toBe(input);
    expect(description(input)).toContain(`Répondez à « ${AUDIENCE} » avant d'envoyer.`);
    const ids = input.getAttribute('aria-describedby')!.split(/\s+/);
    const scope = input.getRootNode() as ShadowRoot;
    expect(ids.some((i) => scope.getElementById(i)?.getAttribute('role') === 'alert'), 'the message is announced by role="alert"').toBe(true);
  });

  it('replaces the field with JSON when the question is answered from another page while the panel is open (Question answered elsewhere)', async () => {
    await openToAnswer();
    conversations.entries.push(answerOf('JSON'));
    requestEvents.next();
    await afterDebounce();

    const p = panel();
    expect(text(p)).toContain(FORMAT);
    expect(text(p)).toContain('JSON');
    expect(deepAll(p, 'input[type="radio"], textarea')).toHaveLength(0);
    expect(buttonOf(p, 'Envoyer la réponse')).toBeUndefined();
    expect(requests.sent).toEqual([]);
  });

  it('reads the conversation again and shows the answer recorded first on request_already_answered, without sending the text again (Question answered elsewhere)', async () => {
    const p = await openToAnswer();
    requests.outcome = 'already-answered';
    conversations.entries.push(answerOf('JSON'));
    const reads = conversations.reads.length;
    (field(p, 'CSV') as HTMLInputElement).click();
    await submit(p);
    await afterDebounce();

    expect(requests.sent).toEqual([['r1/check', 'CSV']]);
    expect(conversations.reads.length).toBeGreaterThan(reads);
    const now = panel();
    expect(text(now)).toContain('JSON');
    expect(deepAll(now, 'input[type="radio"], textarea')).toHaveLength(0);
    expect(buttonOf(now, 'Envoyer la réponse')).toBeUndefined();
  });

  it('keeps « Comptables » in the field and names the question when the server does not answer (Answer fails)', async () => {
    const p = await openToAnswer(freeQuestion);
    requests.outcome = 'unreachable';
    write(field(p, AUDIENCE), 'Comptables');
    await submit(p);

    expect(requests.sent).toEqual([['r1/check', 'Comptables']]);
    const input = field(panel(), AUDIENCE);
    expect(input.value).toBe('Comptables');
    expect(description(input)).toContain(
      `Votre réponse à « ${AUDIENCE} » n'est pas enregistrée : le serveur du tableau de bord ne répond pas. Votre réponse reste dans le formulaire ; vérifiez que le serveur tourne, puis envoyez de nouveau.`,
    );
  });

  it('says that the question of the run is answered, with no submit and no « Corrections à apporter » (No open question left)', async () => {
    const p = await openToAnswer(() => {
      conversations.entries = [question(), answerOf('JSON')];
    });

    expect(text(p)).toContain('La question de ce run a une réponse. Le run reprend ou a déjà repris : suivez-le depuis sa carte.');
    expect(deepAll(p, 'button[type="submit"]')).toHaveLength(0);
    expect(buttonOf(p, 'Envoyer la réponse')).toBeUndefined();
    expect(deepAll(p, 'label').some((l) => text(l) === 'Corrections à apporter')).toBe(false);
    expect(deepAll(p, 'input, textarea')).toHaveLength(0);
  });

  it('renders the question, its options and the recorded answer as text, not as HTML', async () => {
    const p = await openToAnswer(() => {
      conversations.entries = [question({ text: '<b>Quel</b> format ?', options: ['<i>CSV</i>', 'JSON'] })];
    });

    expect(deepAll(p, 'b, i')).toHaveLength(0);
    expect(text(p)).toContain('<b>Quel</b> format ?');
    expect(text(p)).toContain('<i>CSV</i>');

    conversations.entries.push(answerOf('<img src="x">'));
    requestEvents.next();
    await afterDebounce();

    expect(deepAll(panel(), 'img')).toHaveLength(0);
    expect(text(panel())).toContain('<img src="x">');
  });
});

describe('style of the discussion panel (Panel at phone width)', () => {
  type Placed = { rule: CSSStyleRule; media: string | null };
  const rules = (list: CSSRuleList, media: string | null = null): Placed[] =>
    [...list].flatMap((r) => {
      if (r instanceof CSSStyleRule) return [{ rule: r, media }];
      if (r instanceof CSSMediaRule) return rules(r.cssRules, r.media.mediaText);
      return [];
    });
  const matches = (r: CSSStyleRule, el: Element): boolean =>
    r.selectorText.split(',').some((s) => {
      try {
        return el.matches(s.trim());
      } catch {
        return false; // a selector jsdom cannot evaluate (:host, ::part) does not style the panel here
      }
    });
  const fullWidth = (r: CSSStyleRule): boolean => {
    const s = r.style;
    return s.getPropertyValue('width') === '100%' || s.getPropertyValue('inline-size') === '100%' || s.getPropertyValue('inset') === '0px' || s.getPropertyValue('inset') === '0'
      || (/^0(px)?$/.test(s.getPropertyValue('left')) && /^0(px)?$/.test(s.getPropertyValue('right')))
      || (/^0(px)?$/.test(s.getPropertyValue('inset-inline-start')) && /^0(px)?$/.test(s.getPropertyValue('inset-inline-end')));
  };
  const panelRules = async (): Promise<{ p: HTMLElement; placed: Placed[] }> => {
    await openFromCard();
    const p = panel();
    return { p, placed: rules(SHEET.cssRules).filter(({ rule }) => matches(rule, p)) };
  };

  it('takes the full width below 960 px and is a side panel from 960 px (Panel at phone width)', async () => {
    const { placed } = await panelRules();

    expect(placed.filter(({ media }) => media === null).some(({ rule }) => fullWidth(rule)), 'a full-width rule of the panel outside any media query').toBe(true);
    const wide = placed.filter(({ media }) => media !== null && /min-width:\s*960px/.test(media));
    expect(wide.length, 'a rule of the panel under @media (min-width: 960px)').toBeGreaterThan(0);
    expect(wide.some(({ rule }) => ['width', 'max-width', 'inline-size', 'max-inline-size'].some((p) => !['', '100%', 'auto', 'none'].includes(rule.style.getPropertyValue(p))))).toBe(true);
    expect(placed.flatMap(({ rule }) => [...rule.style].map((p) => rule.style.getPropertyValue(p))).filter((v) => /var\(--(?!pos-)/.test(v))).toEqual([]);
  });

  it('gives each button of the panel a target of at least 36 px (Panel at phone width)', async () => {
    const { p } = await panelRules();
    const buttons = deepAll<HTMLButtonElement>(p, 'button');
    expect(buttons.length).toBeGreaterThan(0);
    // pos-button and pos-chip carry min-height: 36px (positronic/sheet.test.ts).
    buttons.forEach((b) => expect(b.classList.contains('pos-button') || b.classList.contains('pos-chip'), `the class of « ${text(b)} »`).toBe(true));
    const heights = rules(SHEET.cssRules).filter(({ rule }) => buttons.some((b) => matches(rule, b)))
      .map(({ rule }) => rule.style.getPropertyValue('min-height')).filter((v) => v !== '');
    expect(heights.filter((v) => !/^\d+px$/.test(v) || Number.parseInt(v, 10) < 36)).toEqual([]);
  });

  it('moves the panel by opacity only under prefers-reduced-motion: reduce (Panel at phone width)', async () => {
    const { placed } = await panelRules();
    const reduced = placed.filter(({ media }) => media !== null && /prefers-reduced-motion:\s*reduce/.test(media));
    const properties = reduced.flatMap(({ rule }) => [rule.style.getPropertyValue('transition-property'), rule.style.getPropertyValue('transition')]).filter((v) => v !== '');
    expect(properties.length, 'a transition of the panel under reduced motion').toBeGreaterThan(0);
    properties.forEach((v) => v.replace(/!important/, '').split(',').forEach((part) => expect(part.trim().split(/\s+/)[0]).toBe('opacity')));
  });
});

describe('Revision form of the discussion panel (Revision of a change)', () => {
  /** A panel in revision mode for `progress`, in the document, with the texts its `revise` handler receives. */
  const revisionPanel = (progress: ChangeProgress): { element: HTMLElement; revised: string[] } => {
    const revised: string[] = [];
    const p = new DiscussionPanel(item('Export CSV', { id: 'item-1', change: 'export-csv', progress }), { close: () => undefined, revise: (r) => revised.push(r) });
    document.body.append(p.element);
    return { element: p.element, revised };
  };
  const submitForm = (scope: HTMLElement): void => {
    const form = scope.querySelector('form');
    expect(form, 'the revision form').not.toBeNull();
    form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  };
  const errorShown = (scope: HTMLElement): string =>
    [...scope.querySelectorAll<HTMLElement>('.error')].filter((e) => !e.hidden).map((e) => text(e)).join(' ');

  it('calls revise with an empty text, shows no error and names 1 bloquant in its hint on a review to revise (Blockers to resolve)', () => {
    const { element, revised } = revisionPanel(known({ draftingBranch: true, review: { status: 'revise', blocking: 1, nonBlocking: 0, nitpick: 0 } }));

    expect(text(element)).toContain('1 bloquant');
    expect(text(element)).toContain(RESOLVE_HINT(1));
    submitForm(element);

    expect(revised).toEqual(['']);
    expect(errorShown(element)).toBe('');
    expect(element.querySelector('textarea')!.getAttribute('aria-invalid')).toBeNull();
  });

  it('calls no revise and says that the corrections are required for an empty field on a change without review (Empty field)', () => {
    const { element, revised } = revisionPanel(known({ draftingBranch: true }));

    submitForm(element);

    expect(revised).toEqual([]);
    expect(errorShown(element)).toContain(CORRECTIONS_REQUIRED);
    expect(element.querySelector('textarea')!.getAttribute('aria-invalid')).toBe('true');
  });
});
