// @vitest-environment jsdom
import { NEVER, type Observable, of, throwError } from 'rxjs';
import { afterEach, describe, expect, it } from 'vitest';
import type { ChangeGateway } from '../application/change';
import { GatewayRejectedError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { FollowRun, ShowRuns } from '../application/usecases';
import type { ReviewFinding, ReviewRecord } from '../domain/review';
import type { Waiver, WaiverForm } from '../domain/waiver';
import type { ChangeItem } from '../infrastructure/http-change-gateway';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { STYLE } from './change-page-style';
import { configureChange } from './index';
import { configureRequests } from './requests-services';
import { configure } from './services';

// Collapses runs of white space. \s also matches U+202F and U+00A0: the dates compared below hold neither (see WAIVER_RECORDED).
const plain = (s: string | null | undefined): string => (s ?? '').replace(/\s+/g, ' ').trim();

const finding = (f: Partial<ReviewFinding> & Pick<ReviewFinding, 'reviewer' | 'severity' | 'rawSeverity'>): ReviewFinding => ({
  label: '',
  scope: `scope of ${f.reviewer}`,
  finding: `finding of ${f.reviewer}`,
  recommendation: `recommendation of ${f.reviewer}`,
  ...f,
});

// File order: the unclassified finding comes first, so its place under « Non classé » comes from the grouping.
const PRAISE = finding({ reviewer: 'style', label: 'praise', rawSeverity: 'info', severity: null, finding: 'Clear tables' });
const MAJOR_ZOOM = finding({ reviewer: 'zoom_out', rawSeverity: 'Major', severity: 'non-blocking', finding: 'Scope is wide' });
const LABELLED_BLOCKER = finding({
  reviewer: 'design_critic',
  label: 'issue (blocking)',
  rawSeverity: 'Major',
  severity: 'blocking',
  scope: 'design.md D3',
  finding: 'The CSV format is not defined',
  recommendation: 'Name the columns and the separator',
});
const RAW_BLOCKER = finding({ reviewer: 'comprehension', rawSeverity: 'Blocker', severity: 'blocking', finding: 'Term undefined' });
const MAJOR_STRUCT = finding({ reviewer: 'structural', rawSeverity: 'Major', severity: 'non-blocking', finding: 'Section order' });

const RECORD: ReviewRecord = {
  run: '01JDRV0ABCDEF',
  commit: 'a1b2c3d4e5f6a7b8c9d0',
  status: 'waiting',
  counts: { blocking: 2, nonBlocking: 2, nitpick: 0 },
  findings: [PRAISE, MAJOR_ZOOM, LABELLED_BLOCKER, RAW_BLOCKER, MAJOR_STRUCT],
};

const EXPIRED: Waiver = {
  gate: 'tasks',
  reason: 'Tâches regroupées avant la revue',
  author: 'Camille',
  granted: '2026-10-31',
  expires: '2026-11-30',
  valid: false,
};

const BRANCH = 'docs/propose-export-csv';

const NO_REVIEW = "Ce change n'a pas encore été relu. Lancez sa relecture avec « Faire relire » sur sa carte du tableau.";
const UNREADABLE =
  "La relecture enregistrée sur la branche de rédaction ne peut pas être lue : son fichier egm-review.json ne suit pas le format attendu. Relancez « Faire relire » sur la carte du tableau pour l'écrire à nouveau.";
// « 14 janv. 2027 » is the text of Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' }): it holds no U+202F and no U+00A0.
const WAIVER_RECORDED = "Levée enregistrée. Les prochains runs de export-csv passent le contrôle scope jusqu'au 14 janv. 2027.";
const DAYS_TOO_LONG = 'Une levée dure 30 jours au plus. Saisissez une durée de 1 à 30 jours.';
const LOCAL_WRITES = "Pour enregistrer une levée, ouvrez le tableau de bord sur localhost : cette adresse n'a pas la connexion Forgejo.";

/**
 * Memory gateway: item `it-1` carries change `export-csv` of repository `acme/shop`; a grant on 2026-12-15 puts the waiver first.
 * `item` gives the title and the repository of GET /items/{id}: the page shows the title and links the drafting branch on the forge.
 */
class InMemoryChangeGateway implements ChangeGateway {
  reviewOutcome: Observable<ReviewRecord> = of(RECORD);
  list: Waiver[] = [EXPIRED];
  grants: Array<{ itemId: string; form: WaiverForm }> = [];
  refuseGrant: GatewayRejectedError | null = null;
  gatesRead: string[] = [];

  item = (itemId: string): Observable<ChangeItem> => of({ id: itemId, change: 'export-csv', title: 'Exporter les ventes en CSV', repository: 'acme/shop' });

  review = (): Observable<ReviewRecord> => this.reviewOutcome;

  waivers = (): Observable<readonly Waiver[]> => of([...this.list]);

  grant = (itemId: string, form: WaiverForm): Observable<Waiver> => {
    if (this.refuseGrant !== null) {
      const refusal = this.refuseGrant;
      return throwError(() => refusal);
    }
    this.grants.push({ itemId, form });
    const waiver: Waiver = { gate: form.gate, reason: form.reason, author: form.author, granted: '2026-12-15', expires: '2027-01-14', valid: true };
    this.list = [waiver, ...this.list];
    return of(waiver);
  };
}

/** Text of a node, through the shadow roots of the elements it holds. */
function deepText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) {
    return node.textContent ?? '';
  }
  const shadow = node instanceof Element && node.shadowRoot !== null ? deepText(node.shadowRoot) : '';
  return shadow + [...node.childNodes].map(deepText).join('');
}

/** Elements matching `selector`, in document order, through the shadow roots. */
function deepAll<E extends Element = Element>(root: ParentNode, selector: string): E[] {
  const found: E[] = [];
  const walk = (node: ParentNode): void => {
    for (const el of node.querySelectorAll('*')) {
      if (el.matches(selector)) found.push(el as E);
      if (el.shadowRoot !== null) walk(el.shadowRoot);
    }
  };
  walk(root);
  return found;
}

// jsdom has no matchMedia, which the shell reads for its drawer: no query matches
window.matchMedia = (query: string) =>
  ({ matches: false, media: query, onchange: null, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList;

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
  await new Promise((r) => setTimeout(r, 0));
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

/** Doubles of the services that the shell reads: runs, sources, realtime connection, requests. */
function configureShell(): void {
  const shellRuns: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const runFeed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  configure({
    showRuns: new ShowRuns(shellRuns, runFeed, runRequests), followRun: new FollowRun(shellRuns, runFeed, runRequests),
    clock: { now: () => new Date('2026-12-15T10:00:00Z') }, realtime: connection,
  });
  configureRequests(new RequestsBoard({ listOpen: () => of([]), answer: () => NEVER, resume: () => NEVER }), { changes: () => NEVER });
}

let gateway: InMemoryChangeGateway;

/** Mounts the page in its shell, as `change.html` does, at `/change?item=it-1` (plus `query`). */
async function mount(options: { localWrites?: string; query?: string; setup?: (g: InMemoryChangeGateway) => void } = {}): Promise<ShadowRoot> {
  document.documentElement.dataset['localWrites'] = options.localWrites ?? 'true';
  document.documentElement.dataset['forgeUrl'] = 'https://forge.example';
  history.replaceState(null, '', `/change?item=it-1${options.query ?? ''}`);
  gateway = new InMemoryChangeGateway();
  options.setup?.(gateway);
  configureChange(gateway);
  configureShell();
  document.body.innerHTML =
    '<nexus-shell current="board"><main id="contenu" tabindex="-1"><nexus-change-page></nexus-change-page></main></nexus-shell>';
  const page = document.body.querySelector('nexus-change-page')!;
  expect(page.shadowRoot, 'nexus-change-page is defined and has a shadow root').not.toBeNull();
  await settle();
  return page.shadowRoot!;
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
  delete document.documentElement.dataset['forgeUrl'];
  history.replaceState(null, '', '/');
});

/** The heading whose text starts with `start`. */
function heading(root: ShadowRoot, start: RegExp): Element | undefined {
  return deepAll(root, 'h2, h3, h4').find((h) => start.test(plain(h.textContent)));
}

/** Items of the first list after the heading that starts with `start`, before the next heading. */
function itemsUnder(root: ShadowRoot, start: RegExp): string[] {
  const h = heading(root, start);
  expect(h, `the heading ${start}`).not.toBeUndefined();
  for (let el = h!.nextElementSibling; el !== null && !/^H[1-6]$/.test(el.tagName); el = el.nextElementSibling) {
    const list = el.matches('ul, ol') ? el : el.querySelector('ul, ol');
    // jsdom matches no `:scope > li` inside a shadow root: the children are read directly.
    if (list !== null) return [...list.children].filter((li) => li.tagName === 'LI').map((li) => plain(deepText(li)));
  }
  return [];
}

const follows = (a: Node, b: Node): boolean => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;

const branchLink = (root: ShadowRoot): HTMLAnchorElement | undefined =>
  deepAll<HTMLAnchorElement>(root, 'a').find((a) => (a.getAttribute('href') ?? '').endsWith(BRANCH));

const form = (root: ShadowRoot): HTMLFormElement | undefined => deepAll<HTMLFormElement>(root, 'form')[0];
const field = (root: ShadowRoot, name: keyof WaiverForm): HTMLInputElement | undefined =>
  deepAll<HTMLInputElement>(root, `input[name="${name}"], textarea[name="${name}"]`)[0];

/** Fills the waiver form and submits it, as a person does. */
async function submitWaiver(root: ShadowRoot, values: { gate: string; reason: string; days: string; author: string }): Promise<void> {
  for (const [name, value] of Object.entries(values) as [keyof WaiverForm, string][]) {
    const input = field(root, name);
    expect(input, `the field ${name} of the waiver form`).not.toBeUndefined();
    input!.value = value;
    input!.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
  }
  form(root)!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
}

describe('<nexus-change-page>', () => {
  it('shows the title and change of the item, the status label, the short commit, the run and a link to the drafting branch (Change page)', async () => {
    const root = await mount();
    const text = plain(deepText(root));
    expect(text).toContain('Exporter les ventes en CSV');
    expect(text).toContain('export-csv');
    expect(heading(root, /^Relecture/), 'the section « Relecture »').not.toBeUndefined();
    expect(text).toContain('En attente de votre décision');
    expect(text).toContain('a1b2c3d');
    expect(text).not.toContain('a1b2c3d4e5f6a7b8c9d0');
    expect(text).toContain('01JDRV0ABCDEF');
    const link = branchLink(root);
    expect(link, 'a link to the drafting branch').not.toBeUndefined();
    expect(link!.getAttribute('href')).toContain('acme/shop');
  });

  it('lists both blocking findings first under « Bloquant », each with reviewer, label, scope, finding and recommendation, then the two others under « Non bloquant » (scenario « Findings shown »)', async () => {
    const root = await mount();
    const blocking = heading(root, /^Bloquant/);
    const nonBlocking = heading(root, /^Non bloquant/);
    expect(blocking, 'the group « Bloquant »').not.toBeUndefined();
    expect(nonBlocking, 'the group « Non bloquant »').not.toBeUndefined();
    expect(follows(blocking!, nonBlocking!), '« Bloquant » comes before « Non bloquant »').toBe(true);

    const blockers = itemsUnder(root, /^Bloquant/);
    expect(blockers).toHaveLength(2);
    // Inside a group, the findings follow the order of the reviewers.
    expect(blockers[0]).toContain('comprehension');
    expect(blockers[0]).toContain('Term undefined');
    expect(blockers[1]).toContain('design_critic');
    expect(blockers[1]).toContain('issue (blocking)');
    expect(blockers[1]).toContain('design.md D3');
    expect(blockers[1]).toContain('The CSV format is not defined');
    expect(blockers[1]).toContain('Name the columns and the separator');

    const others = itemsUnder(root, /^Non bloquant/);
    expect(others).toHaveLength(2);
    expect(others[0]).toContain('Section order');
    expect(others[1]).toContain('Scope is wide');
  });

  it('lists a finding labelled praise of severity info last, under « Non classé », with praise and info as the file gives them (scenario « Unclassified finding shown »)', async () => {
    const root = await mount();
    const unclassified = heading(root, /^Non classé/);
    expect(unclassified, 'the group « Non classé »').not.toBeUndefined();
    for (const other of [/^Bloquant/, /^Non bloquant/]) {
      expect(follows(heading(root, other)!, unclassified!), `« Non classé » comes after ${other}`).toBe(true);
    }
    const items = itemsUnder(root, /^Non classé/);
    expect(items).toHaveLength(1);
    expect(items[0]).toContain('praise');
    expect(items[0]).toContain('info');
    expect(items[0]).toContain('Clear tables');
  });

  it('says that the change has not been reviewed yet and that « Faire relire » on the board launches the review, on 404 review_not_found (scenario « No review »)', async () => {
    const root = await mount({ setup: (g) => (g.reviewOutcome = throwError(() => new GatewayRejectedError(404, 'review_not_found'))) });
    const text = plain(deepText(root));
    expect(text).toContain(NO_REVIEW);
    expect(heading(root, /^Bloquant/)).toBeUndefined();
  });

  it('says that the recorded review cannot be read, links the drafting branch, and does not say that the change has no review, on 422 review_unreadable (scenario « Unreadable review »)', async () => {
    const root = await mount({ setup: (g) => (g.reviewOutcome = throwError(() => new GatewayRejectedError(422, 'review_unreadable'))) });
    const text = plain(deepText(root));
    expect(text).toContain(UNREADABLE);
    expect(text).not.toContain(NO_REVIEW);
    expect(text).not.toMatch(/pas encore été relu/);
    expect(branchLink(root), 'a link to the drafting branch').not.toBeUndefined();
  });

  it('records the waiver of gate scope for 30 days, shows it first in the list with its expiry date, and says that the next runs find it (scenario « Waiver recorded »)', async () => {
    const root = await mount();
    await submitWaiver(root, { gate: 'scope', reason: 'Le périmètre couvre deux tâches liées', days: '30', author: 'Grégory' });

    expect(gateway.grants).toEqual([
      { itemId: 'it-1', form: { gate: 'scope', reason: 'Le périmètre couvre deux tâches liées', days: 30, author: 'Grégory' } },
    ]);
    expect(plain(deepText(root))).toContain(WAIVER_RECORDED);

    const items = itemsUnder(root, /^Contrôles levés/);
    expect(items).toHaveLength(2);
    expect(items[0]).toContain('scope');
    expect(items[0]).toContain('Le périmètre couvre deux tâches liées');
    expect(items[0]).toContain('Grégory');
    expect(items[0]).toContain('14 janv. 2027');
    expect(items[0]).toContain('Valide');
    expect(items[1]).toContain('tasks');
    expect(items[1]).toContain('30 nov. 2026');
    expect(items[1]).toContain('Expirée');
  });

  it('says on « Durée en jours » that a waiver lasts 30 days at most when the response is 400 invalid_waiver with the field days (scenario « Duration refused »)', async () => {
    const root = await mount({
      setup: (g) => (g.refuseGrant = new GatewayRejectedError(400, 'invalid_waiver', null, { field: 'days' })),
    });
    await submitWaiver(root, { gate: 'scope', reason: 'Le périmètre couvre deux tâches liées', days: '30', author: 'Grégory' });

    const days = field(root, 'days')!;
    expect(plain(days.labels?.[0]?.textContent)).toContain('Durée en jours');
    expect(days.getAttribute('aria-invalid')).toBe('true');
    const scope = days.getRootNode() as ShadowRoot;
    const ids = (days.getAttribute('aria-describedby') ?? '').split(/\s+/).filter(Boolean);
    expect(plain(ids.map((id) => scope.getElementById(id)?.textContent ?? '').join(' '))).toContain(DAYS_TOO_LONG);
    for (const other of ['gate', 'reason', 'author'] as const) {
      expect(field(root, other)!.getAttribute('aria-invalid'), `${other} is not marked invalid`).not.toBe('true');
    }
  });

  it('shows the list of waivers without the form and says to open the dashboard on localhost, with data-local-writes="false" (scenario « Ingress without the sign-in »)', async () => {
    const root = await mount({ localWrites: 'false' });
    expect(form(root)).toBeUndefined();
    expect(deepAll(root, 'input, textarea')).toEqual([]);
    const items = itemsUnder(root, /^Contrôles levés/);
    expect(items).toHaveLength(1);
    expect(items[0]).toContain('tasks');
    expect(plain(deepText(root))).toContain(LOCAL_WRITES);
  });

  it('offers « Contrôle », « Raison », « Durée en jours » (1 to 30, 30 by default) and « Votre nom », every field required, and takes no gate from the URL (Waiver form)', async () => {
    const root = await mount({ query: '&gate=scope' });
    const labels = { gate: 'Contrôle', reason: 'Raison', days: 'Durée en jours', author: 'Votre nom' } as const;
    for (const [name, label] of Object.entries(labels) as [keyof WaiverForm, string][]) {
      const input = field(root, name);
      expect(input, `the field ${name}`).not.toBeUndefined();
      expect(plain(input!.labels?.[0]?.textContent)).toContain(label);
      expect(input!.required, `${name} is required`).toBe(true);
    }
    const days = field(root, 'days')!;
    expect(days.value).toBe('30');
    expect(days.getAttribute('min')).toBe('1');
    expect(days.getAttribute('max')).toBe('30');
    expect(field(root, 'gate')!.value).toBe('');
    expect(plain(deepText(root))).not.toContain(LOCAL_WRITES);
  });

  it('has one primary action, « Enregistrer la levée », and every button uses pos-button (Change page)', async () => {
    const root = await mount();
    const buttons = deepAll<HTMLButtonElement>(root, 'button');
    expect(buttons.length).toBeGreaterThan(0);
    expect(buttons.filter((b) => !b.classList.contains('pos-button')).map((b) => plain(b.textContent))).toEqual([]);
    const primary = buttons.filter((b) => b.classList.contains('primary'));
    expect(primary.map((b) => plain(b.textContent))).toEqual(['Enregistrer la levée']);
  });
});

describe('style of the change page (Change page layout and accessibility)', () => {
  it('declares no height below 36 px', () => {
    const css = STYLE;
    expect(css).not.toBe('');
    const heights = [...css.matchAll(/(?:^|[\s;{])(?:min-)?height:\s*(\d+)px/g)].map(([, px = '0']) => Number(px));
    expect(heights.filter((px) => px < 36)).toEqual([]);
  });
});
