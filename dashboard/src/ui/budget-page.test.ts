// @vitest-environment jsdom
import { NEVER, type Observable, of, throwError } from 'rxjs';
import { afterEach, describe, expect, it } from 'vitest';
import type { BudgetGateway, CapsChange } from '../application/budget';
import { GatewayRejectedError, type OperatorRefusal } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import type { BudgetEntry, BudgetReading, CapChange, CapReading } from '../domain/budget';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureBudget } from './index';
import { configureRequests } from './requests-services';
import { configure } from './services';

// Intl writes U+202F and U+00A0 before « € », before « % » and between groups of digits.
// The class below is written with escapes; the expected strings use plain spaces.
const plain = (s: string | null | undefined): string => (s ?? '').replace(/[\u202F\u00A0]/g, ' ').replace(/\s+/g, ' ').trim();

const unset: CapReading = { spent: 0, cap: null, remaining: 0, share: 0, state: 'unset' };

const eurosCap = (spent: number, cap: number): CapReading => ({
  spent,
  cap,
  remaining: Math.max(cap - spent, 0),
  share: Math.round((spent * 100) / cap),
  state: spent >= cap ? 'exhausted' : spent * 100 >= cap * 80 ? 'warning' : 'ok',
});

const SET_50: CapChange = { at: '2026-11-03T08:00:00Z', author: 'local', kind: 'euros', old: null, new: 50_000_000 };

/** Project `acme` stopped at 52 € on a cap of 50 €, with two runs cancelled for budget. */
const stopped: BudgetReading = {
  project: 'acme',
  monthEnd: '2026-11-30T23:59:59Z',
  tokens: unset,
  euros: eurosCap(52_000_000, 50_000_000),
  cancelledRuns: ['01JDA1X', '01JDA2Y'],
  history: [SET_50],
};

const INVALID: OperatorRefusal = {
  title: 'Un plafond doit être supérieur à zéro',
  hint: 'Saisissez un montant supérieur à zéro, ou videz le champ pour retirer le plafond.',
};

const NO_FORM =
  "Pour modifier un plafond, ouvrez le tableau de bord sur localhost, ou demandez à l'administrateur d'activer la connexion Forgejo.";
const SIGN_IN_REQUIRED =
  "Le plafond n'a pas changé. Modifier un plafond demande la connexion Forgejo, absente sur cette adresse. Ouvrez le tableau de bord sur localhost pour le faire.";

/** Memory gateway: one project `acme`; a write records the change first in the history, at 2026-11-26 09:30 UTC. */
class InMemoryBudgetGateway implements BudgetGateway {
  readings = new Map<string, BudgetReading>([['acme', stopped]]);
  writes: Array<{ project: string; caps: CapsChange }> = [];
  refuseWrite: GatewayRejectedError | null = null;

  list = (): Observable<readonly BudgetEntry[]> =>
    of([...this.readings.values()].map((reading): BudgetEntry => ({ project: reading.project, reading })));

  get = (project: string): Observable<BudgetReading> => {
    const found = this.readings.get(project);
    return found === undefined ? throwError(() => new GatewayRejectedError(404, 'project_unknown')) : of(found);
  };

  setCaps = (project: string, caps: CapsChange): Observable<BudgetReading> => {
    if (this.refuseWrite !== null) {
      const refusal = this.refuseWrite;
      return throwError(() => refusal);
    }
    const found = this.readings.get(project);
    if (found === undefined) {
      return throwError(() => new GatewayRejectedError(404, 'project_unknown'));
    }
    if (caps.eurosMicros === 0 || caps.tokens === 0) {
      return throwError(() => new GatewayRejectedError(422, 'budget_invalid', INVALID));
    }
    this.writes.push({ project, caps });
    const change: CapChange = { at: '2026-11-26T09:30:00Z', author: 'local', kind: 'euros', old: found.euros.cap, new: caps.eurosMicros };
    const next: BudgetReading = {
      ...found,
      euros: caps.eurosMicros === null ? unset : eurosCap(found.euros.spent, caps.eurosMicros),
      history: [change, ...found.history],
    };
    this.readings.set(project, next);
    return of(next);
  };
}

/** Text of a node, through the shadow roots of the elements it holds (the page may embed `<nexus-budget-gauge>`). */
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
    showRuns: new ShowRuns(shellRuns, runFeed, runRequests), followRun: new FollowRun(shellRuns, runFeed, runRequests), watchSource: new WatchSource(shellRuns, runFeed),
    clock: { now: () => new Date('2026-11-26T10:00:00Z') }, realtime: connection,
  });
  configureRequests(new RequestsBoard({ listOpen: () => of([]), answer: () => NEVER, resume: () => NEVER }), { changes: () => NEVER });
}

let gateway: InMemoryBudgetGateway;

/** Mounts the page in its shell, as `budget.html` does, at `/budget?project=<project>`. */
async function mount(options: { project?: string; localWrites?: string; setup?: (g: InMemoryBudgetGateway) => void } = {}): Promise<ShadowRoot> {
  document.documentElement.dataset['localWrites'] = options.localWrites ?? 'true';
  history.replaceState(null, '', `/budget?project=${options.project ?? 'acme'}`);
  gateway = new InMemoryBudgetGateway();
  options.setup?.(gateway);
  configureBudget(gateway);
  configureShell();
  document.body.innerHTML =
    '<nexus-shell current="backlog" crumb="Budget"><main id="contenu" tabindex="-1"><nexus-budget-page></nexus-budget-page></main></nexus-shell>';
  const page = document.body.querySelector('nexus-budget-page')!;
  expect(page.shadowRoot, 'nexus-budget-page is defined and has a shadow root').not.toBeNull();
  await settle();
  return page.shadowRoot!;
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
  history.replaceState(null, '', '/');
});

const form = (root: ShadowRoot): HTMLFormElement | undefined => deepAll<HTMLFormElement>(root, 'form')[0];
const field = (root: ShadowRoot, name: 'euros' | 'tokens'): HTMLInputElement | undefined =>
  deepAll<HTMLInputElement>(root, `input[name="${name}"]`)[0];

/** Types `value` in the euro field and submits the form, as a person does. */
async function submitEuros(root: ShadowRoot, value: string): Promise<HTMLInputElement> {
  const input = field(root, 'euros');
  expect(input, 'the euro field of the form').not.toBeUndefined();
  input!.value = value;
  input!.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
  form(root)!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
  return input!;
}

/** Items of the history list, under the heading that starts with « Historique ». */
function historyItems(root: ShadowRoot): string[] {
  const heading = deepAll(root, 'h2, h3').find((h) => /^Historique/.test(plain(h.textContent)));
  expect(heading, 'the heading of the history').not.toBeUndefined();
  const section = heading!.closest('section') ?? heading!.parentElement!;
  return [...section.querySelectorAll('li')].map((li) => plain(deepText(li)));
}

describe('<nexus-budget-page>', () => {
  it('says that the cap is reached, lists the cancelled runs with a link to each, and puts the form of the caps first (scenario « Project stopped for budget »)', async () => {
    const root = await mount();
    const text = plain(deepText(root));
    expect(text).toContain('Plafond atteint');
    expect(text).toContain("52,00 € sur 50,00 € · 104 % · jusqu'au 30 nov.");
    const meter = deepAll(root, '[role="meter"]').find((m) => m.getAttribute('aria-label') === 'Budget en euros');
    expect(meter, 'the meter of the euro cap, the cap reached').not.toBeUndefined();
    expect(plain(deepText(meter!))).toContain('Plafond atteint');

    const runLinks = deepAll<HTMLAnchorElement>(root, 'a').filter((a) => /^runs\//.test(a.getAttribute('href') ?? ''));
    expect(runLinks.map((a) => a.getAttribute('href'))).toEqual(['runs/01JDA1X', 'runs/01JDA2Y']);

    const f = form(root);
    expect(f, 'the form of the monthly caps').not.toBeUndefined();
    expect(f!.compareDocumentPosition(runLinks[0]!) & Node.DOCUMENT_POSITION_FOLLOWING, 'the form comes before the cancelled runs').toBeTruthy();
    const firstHistory = deepAll(root, 'h2, h3').find((h) => /^Historique/.test(plain(h.textContent)));
    expect(f!.compareDocumentPosition(firstHistory!) & Node.DOCUMENT_POSITION_FOLLOWING, 'the form comes before the history').toBeTruthy();
  });

  it('shows the new gauge and the change first in the history after a cap raised from 50 € to 80 €, without reload (scenario « Cap raised »)', async () => {
    const root = await mount();
    const page = document.body.querySelector('nexus-budget-page');
    await submitEuros(root, '80');

    expect(gateway.writes).toEqual([{ project: 'acme', caps: { tokens: null, eurosMicros: 80_000_000 } }]);
    expect(document.body.querySelector('nexus-budget-page'), 'the same page, not reloaded').toBe(page);
    const text = plain(deepText(root));
    expect(text).toContain("52,00 € sur 80,00 € · 65 % · jusqu'au 30 nov.");
    expect(text).not.toContain('Plafond atteint');

    const items = historyItems(root);
    expect(items).toHaveLength(2);
    expect(items[0]).toContain('50,00 €');
    expect(items[0]).toContain('80,00 €');
    expect(items[0]).toContain('26 nov.');
    expect(items[1]).toContain('50,00 €');
    expect(items[1]).toContain('3 nov.');
  });

  it('keeps a refused value in its field and shows the title and hint of budget_invalid on it (scenario « Value refused »)', async () => {
    const root = await mount();
    const input = await submitEuros(root, '0');

    expect(plain(input.value)).toBe('0');
    expect(gateway.writes).toEqual([]);
    const scope = input.getRootNode() as ShadowRoot;
    const ids = (input.getAttribute('aria-describedby') ?? '').split(/\s+/).filter(Boolean);
    const shown = plain(ids.map((id) => scope.getElementById(id)?.textContent ?? '').join(' '));
    expect(shown).toContain(INVALID.title);
    expect(shown).toContain(INVALID.hint);
    expect(input.getAttribute('aria-invalid')).toBe('true');
  });

  it('shows the caps with no form and says how to change a cap with data-local-writes="false" (scenario « Address without the write marker »)', async () => {
    const root = await mount({ localWrites: 'false' });
    expect(form(root)).toBeUndefined();
    expect(deepAll(root, 'input')).toEqual([]);
    const text = plain(deepText(root));
    expect(text).toContain("52,00 € sur 50,00 € · 104 % · jusqu'au 30 nov.");
    expect(text).toContain(NO_FORM);
  });

  it('offers the form of the two monthly caps with data-local-writes="true"', async () => {
    const root = await mount({ localWrites: 'true' });
    expect(form(root)).not.toBeUndefined();
    expect(field(root, 'euros'), 'the euro field').not.toBeUndefined();
    expect(field(root, 'tokens'), 'the token field').not.toBeUndefined();
    expect(plain(deepText(root))).not.toContain(NO_FORM);
  });

  it('keeps the value in its field and shows the French text of sign_in_required when the write is answered 403 (scenario « Write refused by the write guard »)', async () => {
    const root = await mount({ setup: (g) => (g.refuseWrite = new GatewayRejectedError(403, 'sign_in_required')) });
    const input = await submitEuros(root, '80');

    expect(plain(input.value)).toBe('80');
    const text = plain(deepText(root));
    expect(text).toContain(SIGN_IN_REQUIRED);
    expect(text).toContain("52,00 € sur 50,00 € · 104 % · jusqu'au 30 nov.");
  });

  it('says that the project is unknown and links to the list of runs (scenario « Unknown project »)', async () => {
    const root = await mount({ project: 'ghost' });
    const text = plain(deepText(root));
    expect(text).toMatch(/inconnu/);
    expect(text).toContain('ghost');
    expect(form(root)).toBeUndefined();
    const back = deepAll<HTMLAnchorElement>(root, 'a').find((a) => a.getAttribute('href') === './');
    expect(back, 'a link to the list of runs').not.toBeUndefined();
  });
});
