// @vitest-environment jsdom
import { NEVER, of, Subject, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard, type RequestsGateway } from '../application/requests';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { ConversationEntry } from '../domain/conversation';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureRequests } from './requests-services';
import { configure } from './services';
import './index';

// Loaded per test, so that a missing module fails each test instead of the whole file.
const MODULE = './run-conversation';
let M: typeof import('./run-conversation');
beforeEach(async () => {
  M = (await import(/* @vite-ignore */ MODULE)) as typeof M;
});

const question = (over: Partial<ConversationEntry> = {}): ConversationEntry => ({
  kind: 'question', request: 'r1/check', sequence: 1, text: 'Quelle option choisir ?', at: new Date('2026-11-26T10:00:00Z'), options: ['A', 'B'], ...over,
});
const answer = (text: string): ConversationEntry => ({
  kind: 'answer', request: 'r1/check', sequence: 1, text, at: new Date('2026-11-26T10:05:00Z'), options: [],
});

class FakeConversations {
  entries: ConversationEntry[] = [question()];
  reads: string[] = [];
  conversation = (runId: string): Observable<readonly ConversationEntry[]> => {
    this.reads.push(runId);
    return of([...this.entries]);
  };
}

const request = (id: string, over: Partial<AgentRequest> = {}): AgentRequest => ({
  id, itemId: 'item-1', runId: 'r1', kind: 'decision', question: 'Quelle option choisir ?', options: ['A', 'B'], recommended: null,
  resumeStep: 'check', sequence: 1, state: 'open', response: null, deadline: new Date('2026-11-27T10:00:00Z'), overdue: false, ...over,
});

/** The gateway of the « À traiter par vous » page: the first answer to a request stands. */
class FakeRequests implements RequestsGateway {
  sent: [string, string][] = [];
  recorded = new Set<string>();
  listOpen = (): Observable<readonly AgentRequest[]> => of([request('r1/check')]);
  resume = (): Observable<void> => of(undefined);
  answer = (id: string, text: string): Observable<AgentRequest> => {
    this.sent.push([id, text]);
    if (this.recorded.has(id)) return throwError(() => new GatewayRejectedError(409, 'request_already_answered'));
    this.recorded.add(id);
    return of(request(id, { state: 'answered', response: text }));
  };
}

class FakeEventSource implements EventSourceLike {
  readyState = 1;
  onopen = null;
  onerror = null;
  constructor(readonly url: string) {}
  addEventListener(): void {}
  close(): void {}
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));
const settle = async () => {
  await frame();
  await wait(0);
  await frame();
};

let conversations: FakeConversations;
let requests: FakeRequests;
let feed: Subject<void>;
let root: ShadowRoot;

async function mount(setup: (c: FakeConversations) => void = () => undefined): Promise<void> {
  const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  configure({
    showRuns: new ShowRuns(runs, runFeed, runRequests), followRun: new FollowRun(runs, runFeed, runRequests), watchSource: new WatchSource(runs, runFeed),
    clock: { now: () => new Date('2026-11-26T11:00:00Z') }, realtime: connection,
  });
  conversations = new FakeConversations();
  setup(conversations);
  M.configureConversation(conversations);
  requests = new FakeRequests();
  feed = new Subject<void>();
  configureRequests(new RequestsBoard(requests), { changes: () => feed });
  document.body.innerHTML = '<nexus-run-conversation run-id="r1"></nexus-run-conversation>';
  const host = document.body.firstElementChild!;
  expect(host.shadowRoot, 'nexus-run-conversation is defined and has a shadow root').not.toBeNull();
  root = host.shadowRoot!;
  await settle();
}

const button = (label: string): HTMLButtonElement | null =>
  [...root.querySelectorAll<HTMLButtonElement>('form button')].find((b) => b.textContent?.trim() === label) ?? null;
const freeField = (): HTMLInputElement | HTMLTextAreaElement | null =>
  root.querySelector<HTMLInputElement | HTMLTextAreaElement>('form textarea, form input[type="text"]');

describe('<nexus-run-conversation>', () => {
  it('shows a button per option and a free answer field on an open question, and answers through the requests board (Open question)', async () => {
    await mount();
    expect(conversations.reads).toEqual(['r1']);
    expect(root.textContent).toContain('Quelle option choisir ?');
    expect(button('A'), 'the button of option A').not.toBeNull();
    expect(button('B'), 'the button of option B').not.toBeNull();
    const field = freeField();
    expect(field, 'the free answer field').not.toBeNull();
    expect(field!.labels?.length ?? 0, 'the label of the free answer field').toBeGreaterThan(0);

    button('B')!.click();
    await settle();
    expect(requests.sent).toEqual([['r1/check', 'B']]);
  });

  it('shows an answer given from another page without a reload, and its answer form disappears (Answer from another page)', async () => {
    await mount();
    expect(root.querySelector('form'), 'the answer form of the open question').not.toBeNull();

    conversations.entries = [question(), answer('Option retenue : A')];
    feed.next();
    await wait(60); // one read per burst of REFRESH_DEBOUNCE_MS (50 ms)
    await settle();

    expect(conversations.reads).toEqual(['r1', 'r1']);
    expect(root.querySelector('form')).toBeNull();
    expect(button('A')).toBeNull();
    const texts = [...root.querySelectorAll('li')].map((li) => li.textContent ?? '');
    expect(texts).toHaveLength(2);
    expect(texts[0]).toContain('Quelle option choisir ?');
    expect(texts[1]).toContain('Option retenue : A');
    expect(requests.sent).toEqual([]);
  });

  it('says « Aucune question pour ce run. » when the chain asked nothing (Empty conversation)', async () => {
    await mount((c) => { c.entries = []; });
    expect(root.textContent).toContain('Aucune question pour ce run.');
    expect(root.querySelector('form')).toBeNull();
  });

  it('renders questions and answers as text, not as HTML', async () => {
    await mount((c) => {
      c.entries = [
        question({ request: 'r1/q1', text: '<b>gras</b> ?', options: [] }),
        { ...answer('<img src="x" onerror="alert(1)">'), request: 'r1/q1' },
      ];
    });
    expect(root.querySelector('b')).toBeNull();
    expect(root.querySelector('img')).toBeNull();
    expect(root.textContent).toContain('<b>gras</b> ?');
    expect(root.textContent).toContain('<img src="x" onerror="alert(1)">');
  });
});
