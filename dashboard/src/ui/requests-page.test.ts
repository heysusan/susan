// @vitest-environment jsdom
import { NEVER, of, Subject, throwError, type Observable } from 'rxjs';
import { afterEach, beforeEach } from 'vitest';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard, type RequestsGateway } from '../application/requests';
import { FollowRun, ShowRuns } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { ReviewFinding, ReviewRecord } from '../domain/review';
import type { ChangeItem } from '../infrastructure/http-change-gateway';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureRequests } from './requests-services';
import { configure } from './services';
import './index';

const deadline = new Date('2026-11-02T10:00:00Z');
const request = (id: string, over: Partial<AgentRequest> = {}): AgentRequest => ({
  id, itemId: 'item-1', runId: 'run-1', kind: 'decision', question: `Question ${id}`, options: ['A', 'B'], recommended: 'A', resumeStep: 'check',
  sequence: 1, state: 'open', response: null, deadline, overdue: false, ...over,
});

class FakeGateway implements RequestsGateway {
  open: AgentRequest[] = [request('run-1/q1'), request('run-2/q1', { itemId: 'item-2', kind: 'validation', options: [], recommended: null, overdue: true, runId: 'run-2' })];
  listResult: Observable<readonly AgentRequest[]> | null = null;
  answerError: Error | null = null;
  resumeError: Error | null = null;
  answers: [string, string][] = [];
  resumed: string[] = [];
  reads = 0;
  listOpen = (): Observable<readonly AgentRequest[]> => {
    this.reads++;
    return this.listResult ?? of([...this.open]);
  };
  answer = (id: string, text: string): Observable<AgentRequest> => {
    this.answers.push([id, text]);
    return this.answerError !== null ? throwError(() => this.answerError) : of(request(id, { state: 'answered', response: text }));
  };
  resume = (id: string): Observable<void> => {
    this.resumed.push(id);
    return this.resumeError !== null ? throwError(() => this.resumeError) : of(undefined);
  };
}

/** Double of the change gateway: the review and the item of each item id; an absent review answers 404 `review_not_found`. */
class FakeChangeGateway {
  readonly reviews = new Map<string, ReviewRecord>();
  readonly items = new Map<string, ChangeItem>();
  readonly reviewReads: string[] = [];
  readonly itemReads: string[] = [];
  review = (itemId: string): Observable<ReviewRecord> => {
    this.reviewReads.push(itemId);
    const found = this.reviews.get(itemId);
    return found === undefined ? throwError(() => new GatewayRejectedError(404, 'review_not_found')) : of(found);
  };
  item = (itemId: string): Observable<ChangeItem> => {
    this.itemReads.push(itemId);
    return of(this.items.get(itemId) ?? { id: itemId, change: null, title: `Item ${itemId}`, repository: null });
  };
}

// jsdom ne fait pas de mise en page : il n'a pas scrollIntoView
Element.prototype.scrollIntoView = () => undefined;
// jsdom n'a pas matchMedia, que le shell lit pour son tiroir : aucune requête ne correspond
window.matchMedia = (query: string) =>
  ({ matches: false, media: query, onchange: null, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList;

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};

/** EventSource double of the realtime connection that the shell reads. */
class FakeEventSource implements EventSourceLike {
  static live = new Set<FakeEventSource>();
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(readonly url: string) { FakeEventSource.live.add(this); }
  addEventListener(): void {}
  close(): void { FakeEventSource.live.delete(this); }
}

let gateway: FakeGateway;
let changes: FakeChangeGateway;
let feed: Subject<void>;
let connection: MercureConnection;
let root: ShadowRoot;

/** Doubles of every service that the shell and the page read: runs, sources, realtime connection, requests. */
function configureDoubles(setup: (g: FakeGateway, c: FakeChangeGateway) => void): void {
  FakeEventSource.live.clear();
  const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  configure({
    showRuns: new ShowRuns(runs, runFeed, runRequests), followRun: new FollowRun(runs, runFeed, runRequests),
    clock: { now: () => deadline }, realtime: connection,
  });
  gateway = new FakeGateway();
  changes = new FakeChangeGateway();
  setup(gateway, changes);
  feed = new Subject<void>();
  configureRequests(new RequestsBoard(gateway), { changes: () => feed }, changes);
}

/** Mounts the page in its shell, as `requests.html` does: the shell reads the list, the page shows it. */
async function mount(setup: (g: FakeGateway, c: FakeChangeGateway) => void = () => undefined, attrs = ''): Promise<void> {
  configureDoubles(setup);
  document.body.innerHTML = `<nexus-shell current="requests"><main><nexus-requests-page ${attrs}></nexus-requests-page></main></nexus-shell>`;
  root = document.body.querySelector('nexus-requests-page')!.shadowRoot!;
  await settle();
}

const q = <T extends Element>(selector: string): T => root.querySelector<T>(selector)!;
const cards = (): string[] => [...root.querySelectorAll('article')].map((a) => a.textContent!.replace(/\s+/g, ' ').trim());
const type = (id: string, value: string): void => {
  const input = q<HTMLInputElement>(`[data-key="text:${id}"]`);
  input.value = value;
  input.dispatchEvent(new Event('input', { bubbles: true }));
};
const choose = (id: string, index: number): void => {
  const radio = q<HTMLInputElement>(`[data-key="choice:${id}:${index}"]`);
  radio.checked = true;
  radio.dispatchEvent(new Event('change', { bubbles: true }));
};
const submit = async (id: string) => {
  const form = root.querySelector<HTMLElement>(`article[data-key="${id}"] form`);
  expect(form, `the form of the request card with data-key="${id}"`).not.toBeNull();
  form!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
};
const notice = (): string | undefined => root.querySelector('.notice')?.textContent ?? undefined;

describe('<nexus-requests-page>', () => {
  it('keeps the same shell and navigation nodes when the page receives a real-time event, updates the counter of the shell, and holds no shell of its own (Événement sur la page « À traiter »)', async () => {
    await mount();
    const opened = connection.messages().subscribe(); // the shared connection reaches connected
    [...FakeEventSource.live][0]!.onopen!(new Event('open'));
    await settle();
    const shell = document.body.querySelector('nexus-shell')!;
    const before = [...shell.shadowRoot!.querySelectorAll('*')];
    const count = (): string | null | undefined => shell.shadowRoot!.querySelector('a[href="requests"] .count')?.textContent;
    expect(count()).toBe('2');

    gateway.open = [...gateway.open, request('run-3/q1', { runId: 'run-3' })];
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();

    expect(cards()).toHaveLength(3);
    expect(count()).toBe('3');
    expect(document.body.querySelector('nexus-shell')).toBe(shell);
    expect([...shell.shadowRoot!.querySelectorAll('*')]).toEqual(before);
    expect(before.every((node) => node.isConnected)).toBe(true);
    expect(root.querySelector('nexus-shell')).toBeNull();
    opened.unsubscribe();
  });

  it('gets a single read of the open requests at opening, and one more per change of the feed, the shell holding the reading', async () => {
    await mount();
    expect(gateway.reads).toBe(1);
    expect(cards()).toHaveLength(2);
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();
    expect(gateway.reads).toBe(2);
  });

  it('does not read nor follow the open requests by itself when it is mounted without the shell', async () => {
    configureDoubles(() => undefined);
    document.body.innerHTML = '<nexus-requests-page></nexus-requests-page>';
    await settle();
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();
    expect(gateway.reads).toBe(0);
  });

  it('puts « Actualiser » in the header of the card that holds the requests, and gives nothing to a shell slot', async () => {
    await mount();
    const refresh = q<HTMLButtonElement>('[data-key="refresh"]');
    expect(refresh.textContent).toBe('Actualiser');
    const tools = refresh.closest('.pos-card-tools');
    expect(tools).not.toBeNull();
    expect(tools!.parentElement!.matches('header.pos-card-header')).toBe(true);
    const card = tools!.closest('.pos-card')!;
    expect(card.querySelectorAll('article')).toHaveLength(2);
    expect(root.querySelector('[slot="actions"]')).toBeNull();
  });

  it('adopts the shared Positronic sheet', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    await mount();
    expect(root.adoptedStyleSheets).toContain(POSITRONIC_SHEET);
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    const { RequestsPageElement } = await import('./requests-page');
    await mount();
    expect(RequestsPageElement.sheets).toContain(POSITRONIC_SHEET);
    expect(root.adoptedStyleSheets).toHaveLength(RequestsPageElement.sheets.length);
    RequestsPageElement.sheets.forEach((sheet, i) => expect(root.adoptedStyleSheets[i]).toBe(sheet));
    expect(root.querySelector('style')).toBeNull();
  });

  it('keeps its reading width of 760 px in the adopted sheets (Largeur de lecture)', async () => {
    await mount();
    const css = root.adoptedStyleSheets.flatMap((sheet) => [...sheet.cssRules].map((r) => r.cssText)).join('\n');
    expect(css).toMatch(/max-width: 760px/);
  });

  it('keeps the nodes of the requests, the card and « Actualiser » when a real-time event brings the list again', async () => {
    await mount();
    const before = [...root.querySelectorAll('article')];
    const card = q('section.pos-card');
    const refresh = q('[data-key="refresh"]');
    const text = q('[data-key="text:run-1/q1"]');

    gateway.open = [...gateway.open, request('run-3/q1', { runId: 'run-3' })];
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();

    const after = [...root.querySelectorAll('article')];
    expect(after).toHaveLength(3);
    before.forEach((node) => expect(after).toContain(node));
    expect(q('section.pos-card')).toBe(card);
    expect(q('[data-key="refresh"]')).toBe(refresh);
    expect(q('[data-key="text:run-1/q1"]')).toBe(text);
  });

  it('keeps the focus and the value in the text field of a request when the page emits', async () => {
    await mount();
    const field = q<HTMLInputElement>('[data-key="text:run-1/q1"]');
    field.focus();
    type('run-1/q1', 'en cours de saisie');

    await submit('run-2/q1'); // empty answer on the other request: the page emits its error
    expect(q('#e-run-2\\/q1').textContent).toContain('Choisissez une option');
    field.focus();
    gateway.open = [...gateway.open, request('run-3/q1', { runId: 'run-3' })];
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();

    expect(q('[data-key="text:run-1/q1"]')).toBe(field);
    expect(root.activeElement).toBe(field);
    expect(field.value).toBe('en cours de saisie');
  });

  it('updates the error and aria-invalid of a request in place, without replacing its fields', async () => {
    await mount();
    const field = q<HTMLInputElement>('[data-key="text:run-1/q1"]');
    const send = q<HTMLButtonElement>('[data-key="submit:run-1/q1"]');
    await submit('run-1/q1');
    expect(field.getAttribute('aria-invalid')).toBe('true');
    expect(q('[data-key="text:run-1/q1"]')).toBe(field);
    expect(q('[data-key="submit:run-1/q1"]')).toBe(send);
  });

  it('refreshes on Enter on « Actualiser » and keeps the same focused button, with no press feedback (Appui au clavier)', async () => {
    await mount();
    const refresh = q<HTMLButtonElement>('[data-key="refresh"]');
    refresh.focus();
    // a browser turns Enter on a focused button into a click
    refresh.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    refresh.click();
    await new Promise((r) => setTimeout(r, 120));
    await settle();

    expect(gateway.reads).toBe(2);
    expect(q('[data-key="refresh"]')).toBe(refresh);
    expect(root.activeElement).toBe(refresh);
    expect(refresh.getAttribute('style')).toBeNull();
    const css = root.adoptedStyleSheets.flatMap((sheet) => [...sheet.cssRules].map((r) => r.cssText)).join('\n');
    // the press feedback lives only behind :active:not(:focus-visible), which a keyboard activation never matches
    for (const rule of css.split('\n').filter((r) => r.includes('scale(0.97)'))) {
      expect(rule).toContain(':active:not(:focus-visible)');
    }
  });

  it('shows a loading state, announced to assistive technology, while the requests are read', async () => {
    await mount((g) => (g.listResult = NEVER));
    expect(q('[role="status"]').getAttribute('aria-busy')).toBe('true');
    expect(root.textContent).toContain('Chargement des demandes');
  });

  it('says there is nothing to do, and why a request will show up, when no run waits', async () => {
    await mount((g) => (g.open = []));
    expect(root.textContent).toContain('Rien à traiter');
    expect(root.textContent).toContain('vous recevez un lien par notification');
  });

  it('explains a failure and offers to read again', async () => {
    await mount((g) => (g.listResult = throwError(() => new GatewayUnreachableError())));
    expect(q('.problem').getAttribute('role')).toBe('alert');
    expect(q('.problem').textContent).toContain('Réessayer');
  });

  it('lists the open requests by item, with the kind, the run, the deadline and what happens without an answer', async () => {
    await mount();
    const [decision, validation] = cards();
    expect(root.textContent).toContain('Item item-1');
    expect(root.textContent).toContain('Item item-2');
    expect(decision).toContain('Décision');
    expect(decision).toContain('Run run-1');
    expect(decision).toContain('(recommandée)');
    expect(decision).toContain("l'option recommandée « A » est appliquée");
    expect(validation).toContain('Validation');
    expect(validation).toContain('Délai dépassé');
    expect(validation).toContain("n'est jamais décidée à votre place");
  });

  it('puts the request of a notification link first', async () => {
    await mount(() => undefined, 'request="run-2/q1"');
    expect(cards()[0]).toContain('Question run-2/q1');
  });

  it('sends the chosen option and shows that the run resumes; the request leaves the list', async () => {
    await mount();
    choose('run-1/q1', 1);
    await submit('run-1/q1');

    expect(gateway.answers).toEqual([['run-1/q1', 'B']]);
    expect(notice()).toContain('Le run reprend');
    expect(cards()).toHaveLength(1);
  });

  it('prefers the typed answer to the chosen option', async () => {
    await mount();
    choose('run-1/q1', 0);
    type('run-1/q1', ' ni A ni B ');
    await submit('run-1/q1');
    expect(gateway.answers).toEqual([['run-1/q1', 'ni A ni B']]);
  });

  it('asks for an answer before sending anything, next to the field', async () => {
    await mount();
    await submit('run-1/q1');
    expect(gateway.answers).toEqual([]);
    expect(q('#e-run-1\\/q1').textContent).toContain('Choisissez une option');
    expect(q('[data-key="text:run-1/q1"]').getAttribute('aria-invalid')).toBe('true');
  });

  it('tells that someone answered first and removes the request: the first answer stands', async () => {
    await mount((g) => (g.answerError = new GatewayRejectedError(409, 'request_already_answered')));
    type('run-1/q1', 'B');
    await submit('run-1/q1');
    expect(notice()).toContain('la première réponse est conservée');
    expect(cards()).toHaveLength(1);
    expect(q('.notice').getAttribute('role')).toBe('alert');
  });

  it('keeps the typed answer in the form when the server does not answer', async () => {
    await mount((g) => (g.answerError = new GatewayUnreachableError()));
    type('run-1/q1', 'ma réponse');
    await submit('run-1/q1');

    expect(q('#e-run-1\\/q1').textContent).toContain("votre réponse n'est pas partie");
    expect(q<HTMLInputElement>('[data-key="text:run-1/q1"]').value).toBe('ma réponse');
    expect(cards()).toHaveLength(2);
  });

  it('keeps the answer when the run did not resume, and offers to resume again', async () => {
    await mount((g) => (g.answerError = new GatewayRejectedError(502, 'resume_failed')));
    type('run-1/q1', 'A');
    await submit('run-1/q1');
    expect(notice()).toContain("le run n'a pas repris");

    q<HTMLButtonElement>('[data-key="notice:action"]').click();
    await settle();
    expect(gateway.resumed).toEqual(['run-1/q1']);
    expect(notice()).toContain('La reprise du run est ordonnée');
  });

  it('says why the operator refused the resumption, with its title and its hint', async () => {
    await mount((g) => (g.answerError = new GatewayRejectedError(502, 'resume_failed', { title: 'Identifiants du projet manquants', hint: 'Créez le fichier forge-token du projet.' })));
    type('run-1/q1', 'A');
    await submit('run-1/q1');
    expect(notice()).toContain('Identifiants du projet manquants');
    expect(notice()).toContain('Créez le fichier forge-token du projet.');
    expect(q('[data-key="notice:action"]')).not.toBeNull();
  });

  it('lets a person retry a resumption that fails again', async () => {
    await mount((g) => {
      g.answerError = new GatewayRejectedError(502, 'resume_failed');
      g.resumeError = new GatewayRejectedError(502, 'resume_failed');
    });
    type('run-1/q1', 'A');
    await submit('run-1/q1');
    q<HTMLButtonElement>('[data-key="notice:action"]').click();
    await settle();
    expect(notice()).toContain("n'a pas abouti de nouveau");
    expect(q('[data-key="notice:action"]')).not.toBeNull();
  });

  it('never builds markup from a question: the text stays text', async () => {
    await mount((g) => (g.open = [request('run-1/q1', { question: '<img src=x onerror=alert(1)>' })]));
    expect(root.querySelector('article img')).toBeNull();
    expect(cards()[0]).toContain('<img src=x onerror=alert(1)>');
  });
});

describe('<nexus-requests-page> opened from a notification on a phone', () => {
  const PHONE_WIDTH = 375;

  // jsdom ne fait pas de mise en page : le test fixe la largeur d'un téléphone et vérifie ce que la page promet à cette largeur,
  // c'est-à-dire la demande du lien en tête et repérée, son formulaire complet, des cibles tactiles de 44 px, un seul flux vertical.
  beforeEach(() => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: PHONE_WIDTH });
    Element.prototype.scrollIntoView = () => undefined;
  });
  afterEach(() => history.replaceState(null, '', '/'));

  it('opens on the request of the link, marks it and focuses its first control', async () => {
    history.replaceState(null, '', '/requests?request=run-2%2Fq1');
    await mount();

    const [first] = [...root.querySelectorAll('article')];
    expect(first!.getAttribute('data-key')).toBe('run-2/q1');
    expect(first!.getAttribute('aria-current')).toBe('true');
    expect(first!.classList.contains('linked')).toBe(true);
    expect(root.querySelector('article.linked input')).toBe(root.activeElement);
  });

  it('lets the whole answer be given on that one request: choice or text, then send', async () => {
    history.replaceState(null, '', '/requests?request=run-1%2Fq1');
    await mount();
    choose('run-1/q1', 0);
    await submit('run-1/q1');

    expect(gateway.answers).toEqual([['run-1/q1', 'A']]);
    expect(notice()).toContain('Le run reprend');
  });

  it('does not take the focus back while the person types', async () => {
    history.replaceState(null, '', '/requests?request=run-1%2Fq1');
    await mount();
    const other = q<HTMLInputElement>('[data-key="text:run-2/q1"]');
    other.focus();
    type('run-2/q1', 'x');
    await settle();
    expect(root.activeElement).toBe(q('[data-key="text:run-2/q1"]'));
  });

  it('is built for a phone first: touch targets of 44 px by default, desktop sizes only behind a width query, one column, a viewport', async () => {
    const { STYLE } = await import('./requests-page-style');
    expect(STYLE).toMatch(/button \{[^}]*min-height: 44px/);
    expect(STYLE).toMatch(/\.option \{[^}]*min-height: 44px/);
    expect(STYLE).toMatch(/@media \(min-width: 640px\)[\s\S]*button, \.option \{ min-height: 36px/);
    expect(STYLE).toMatch(/main \{[^}]*max-width: 760px/);
    const html = (await import('node:fs')).readFileSync('requests.html', 'utf8');
    expect(html).toContain('name="viewport" content="width=device-width, initial-scale=1"');
  });
});

describe('<nexus-requests-page> in real time', () => {
  it('shows a request that a run just opened, without any click', async () => {
    await mount();
    expect(cards()).toHaveLength(2);

    gateway.open = [...gateway.open, request('run-3/q1', { runId: 'run-3', question: 'Nouvelle question' })];
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();

    expect(cards()).toHaveLength(3);
    expect(cards().some((c) => c.includes('Nouvelle question'))).toBe(true);
  });

  it('removes a request that someone else answered', async () => {
    await mount();
    gateway.open = gateway.open.slice(1);
    feed.next();
    await new Promise((r) => setTimeout(r, 120));
    await settle();
    expect(cards()).toHaveLength(1);
  });

  it('stops following when the page leaves the document', async () => {
    await mount();
    document.body.innerHTML = '';
    expect(feed.observed).toBe(false);
  });
});

describe('<nexus-requests-page> with a review decision', () => {
  const DECISION = ['proceed', 'revise', 'abandon'];
  const PACK_QUESTION = 'Review found blocking findings. proceed, revise or abandon?';
  const finding = (f: Partial<ReviewFinding> & Pick<ReviewFinding, 'reviewer' | 'severity' | 'rawSeverity'>): ReviewFinding => ({
    label: '', scope: `scope of ${f.reviewer}`, finding: `finding of ${f.reviewer}`, recommendation: `recommendation of ${f.reviewer}`, ...f,
  });
  const LABELLED_BLOCKER = finding({ reviewer: 'design_critic', label: 'issue (blocking)', rawSeverity: 'Major', severity: 'blocking', scope: 'design.md D3', finding: 'The CSV format is not defined' });
  const RAW_BLOCKER = finding({ reviewer: 'comprehension', rawSeverity: 'Blocker', severity: 'blocking', scope: 'proposal.md', finding: 'Term undefined' });
  const MAJOR = finding({ reviewer: 'structural', rawSeverity: 'Major', severity: 'non-blocking', finding: 'Section order' });
  const review = (findings: readonly ReviewFinding[], status = 'waiting'): ReviewRecord => ({
    run: '01JDRV0ABCDEF', commit: 'a1b2c3d4', status,
    counts: { blocking: findings.filter((f) => f.severity === 'blocking').length, nonBlocking: findings.filter((f) => f.severity === 'non-blocking').length, nitpick: 0 },
    findings,
  });
  const decision = (): AgentRequest => request('run-1/q1', { question: PACK_QUESTION, options: DECISION, recommended: 'revise' });
  const labels = (id: string): string[] => [...root.querySelectorAll(`article[data-key="${id}"] fieldset label`)].map((l) => plain(l.firstChild?.textContent));
  const plain = (s: string | null | undefined): string => (s ?? '').replace(/\s+/g, ' ').trim();
  const question = (id: string): string => plain(root.querySelector(`article[data-key="${id}"] .question`)?.textContent);
  const slot = (id: string): Element | null => root.querySelector(`article[data-key="${id}"] .review`);

  it('sends revise when « Réviser le change » is chosen on a review with 1 blocking finding (Answer from the requests page)', async () => {
    await mount((g, c) => {
      g.open = [decision()];
      c.reviews.set('item-1', review([LABELLED_BLOCKER, MAJOR]));
      c.items.set('item-1', { id: 'item-1', change: 'export-csv', title: 'Export CSV', repository: 'heysusan/app' });
    });

    expect(labels('run-1/q1')).toEqual(['Accepter malgré les bloquants', 'Réviser le change', 'Abandonner le change']);
    const label = [...root.querySelectorAll<HTMLLabelElement>('article[data-key="run-1/q1"] fieldset label')].find((l) => l.textContent!.includes('Réviser le change'))!;
    const radio = root.getElementById(label.htmlFor) as HTMLInputElement;
    expect(radio.value).toBe('revise');
    radio.checked = true;
    radio.dispatchEvent(new Event('change', { bubbles: true }));
    await submit('run-1/q1');

    expect(gateway.answers).toEqual([['run-1/q1', 'revise']]);
    expect(notice()).toContain('Le run reprend');
  });

  it('asks about the blocking findings of both vocabularies, with the change name, and lists them with their reviewer, scope and finding (Blockers in both vocabularies)', async () => {
    await mount((g, c) => {
      g.open = [decision()];
      c.reviews.set('item-1', review([LABELLED_BLOCKER, MAJOR, RAW_BLOCKER]));
      c.items.set('item-1', { id: 'item-1', change: 'export-csv', title: 'Export CSV', repository: 'heysusan/app' });
    });

    expect(question('run-1/q1')).toBe('La relecture de export-csv a trouvé 2 bloquants. Que décidez-vous ?');
    const listed = plain(slot('run-1/q1')?.textContent);
    for (const f of [LABELLED_BLOCKER, RAW_BLOCKER]) {
      expect(listed).toContain(f.reviewer);
      expect(listed).toContain(f.scope);
      expect(listed).toContain(f.finding);
    }
    expect(listed).not.toContain(MAJOR.finding);
    expect(slot('run-1/q1')!.querySelector('a')!.getAttribute('href')).toBe('change?item=item-1');
    expect(changes.reviewReads).toEqual(['item-1']);
    expect(changes.itemReads).toEqual(['item-1']);
  });

  it('keeps the question of the pack, the raw options and an empty slot when the item of a waiting review has no change', async () => {
    await mount((g, c) => {
      g.open = [decision()];
      c.reviews.set('item-1', review([LABELLED_BLOCKER]));
      c.items.set('item-1', { id: 'item-1', change: null, title: 'Export CSV', repository: null });
    });

    expect(changes.itemReads).toEqual(['item-1']);
    expect(question('run-1/q1')).toBe(PACK_QUESTION);
    expect(labels('run-1/q1')).toEqual(DECISION);
    expect(slot('run-1/q1')).not.toBeNull();
    expect(slot('run-1/q1')!.childElementCount).toBe(0);
    expect(plain(slot('run-1/q1')!.textContent)).toBe('');
  });

  it('keeps the question of the pack and the options proceed, revise and abandon when the review answers 404, and an answer still resumes the run (Review not on the forge yet)', async () => {
    await mount((g) => (g.open = [decision()]));

    expect(changes.reviewReads).toEqual(['item-1']);
    expect(changes.itemReads).toEqual([]);
    expect(question('run-1/q1')).toBe(PACK_QUESTION);
    expect(labels('run-1/q1')).toEqual(DECISION);
    expect(slot('run-1/q1')).not.toBeNull();
    expect(plain(slot('run-1/q1')!.textContent)).toBe('');

    choose('run-1/q1', 2);
    await submit('run-1/q1');
    expect(gateway.answers).toEqual([['run-1/q1', 'abandon']]);
    expect(notice()).toContain('Le run reprend');
  });

  it('renders a request with other options as before, without reading the item', async () => {
    await mount((g, c) => {
      c.reviews.set('item-1', review([LABELLED_BLOCKER]));
      c.items.set('item-1', { id: 'item-1', change: 'export-csv', title: 'Export CSV', repository: null });
    });

    expect(question('run-1/q1')).toBe('Question run-1/q1');
    expect(labels('run-1/q1')).toEqual(['A', 'B']);
    expect(plain(slot('run-1/q1')?.textContent)).toBe('');
    expect(changes.itemReads).toEqual([]);
  });
});
