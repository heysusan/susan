// @vitest-environment jsdom
import { BehaviorSubject, NEVER, Observable, of, Subject, throwError } from 'rxjs';
import { TestScheduler } from 'rxjs/testing';
import { GatewayUnreachableError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { type FollowedRun, FollowRun, type ShownRuns, ShowRuns, type View, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { Run, Source } from '../domain/run';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { flameGraph } from './flame-graph';
import { STATUS } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { configureRequests, requestsBoard, requestsFeed } from './requests-services';
import { RunListElement } from './run-list';
import { RunOverviewElement } from './run-overview';
import { configure, realtime, services } from './services';
import { SourceStatusElement } from './source-status';
import './index';

const at = new Date('2026-10-13T09:00:00Z');
const run: Run = {
  id: 'r1', workflow: 'deploy', project: 'park', workflowReadable: true, status: 'running', startedAt: at, finishedAt: null,
  steps: [
    { name: 'build', status: 'completed', startedAt: at, finishedAt: new Date(at.getTime() + 4000) },
    { name: 'test', status: 'failed', startedAt: new Date(at.getTime() + 4000), finishedAt: new Date(at.getTime() + 9000) },
  ],
};

class FakeEventSource implements EventSourceLike {
  static live = new Set<FakeEventSource>();
  static created = 0;
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(readonly url: string) { FakeEventSource.live.add(this); FakeEventSource.created++; }
  addEventListener(): void {}
  close(): void { FakeEventSource.live.delete(this); }
}

/** L'horloge des éléments : fixe, pour que les durées des runs en cours soient exactes. */
const clock = { now: () => new Date(at.getTime() + 90_000) };

function setup(gateway: Partial<RunsGateway> = {}, requests: readonly AgentRequest[] = []) {
  const full: RunsGateway = {
    list: () => of({ runs: [run], total: 1 }), get: () => of(run), source: () => of({ state: 'available', lastSyncAt: at, sources: [] }), ...gateway,
  };
  const connection = new MercureConnection('/hub', (u) => new FakeEventSource(u));
  const feed = new MercureFeed(connection);
  configure({ showRuns: new ShowRuns(full, feed, { listAll: () => of(requests) }), followRun: new FollowRun(full, feed, { listAll: () => of(requests) }), watchSource: new WatchSource(full, feed), clock, realtime: connection });
  return connection;
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const mount = async (html: string) => {
  document.body.innerHTML = html;
  await frame();
  return document.body.firstElementChild as HTMLElement;
};

beforeEach(() => { FakeEventSource.live.clear(); FakeEventSource.created = 0; });

/**
 * Mounts `html` and returns its <nexus-run-summary>. The summary waits 150 ms of a stable `run-id` before it subscribes
 * (debounceTime): the mount runs on the virtual clock of RxJS, flushed, then the render waits for the next frame.
 */
const virtualClock = () => new TestScheduler((actual, expected) => expect(actual).toEqual(expected));
async function summary(html: string): Promise<HTMLElement> {
  expect(customElements.get('nexus-run-summary'), 'index.ts registers <nexus-run-summary>').toBeDefined();
  virtualClock().run(({ flush }) => {
    document.body.innerHTML = html;
    flush();
  });
  await frame();
  const el = document.querySelector<HTMLElement>('nexus-run-summary');
  expect(el?.shadowRoot, 'the shadow root of <nexus-run-summary>').toBeTruthy();
  return el!;
}

describe('<nexus-run-list>', () => {
  it('shows runs with a status text, inside a shadow root, and announces the selection', async () => {
    setup();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const text = el.shadowRoot!.textContent!;
    expect(text).toContain('deploy');
    expect(text).toContain('▶ En cours');
    const selected = vi.fn();
    el.addEventListener('run-selected', (e) => selected((e as CustomEvent).detail));
    el.shadowRoot!.querySelector<HTMLButtonElement>('button.run')!.click();
    expect(selected).toHaveBeenCalledWith({ runId: 'r1' });
  });

  it('measures a running run up to the time of the clock', async () => {
    setup();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(el.shadowRoot!.textContent).toContain('1 min 30 s');
  });

  it('explains a failed load and retries', async () => {
    let calls = 0;
    setup({ list: () => (++calls === 1 ? throwError(() => new GatewayUnreachableError()) : of({ runs: [run], total: 1 })) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(el.shadowRoot!.querySelector('[role=alert]')!.textContent).toContain('ne répond pas');
    el.shadowRoot!.querySelector<HTMLButtonElement>('[role=alert] button')!.click();
    await frame();
    expect(el.shadowRoot!.textContent).toContain('deploy');
  });
});

describe('<nexus-run-summary>', () => {
  const sec = (s: number) => new Date(at.getTime() + s * 1000);
  const done = (name: string, from: number, to: number) => ({ name, status: 'completed' as const, startedAt: sec(from), finishedAt: sec(to) });
  const pending = (name: string) => ({ name, status: 'pending' as const, startedAt: null, finishedAt: null });
  /** A running implement-story: six finished steps of ten, `tests` failed among them, and a step of a sub-workflow. */
  const story: Run = {
    ...run, id: 'story', workflow: 'implement-story', project: null, workflowReadable: true, status: 'running', startedAt: at, finishedAt: null,
    steps: [
      done('plan', 0, 5), done('spec', 5, 10), done('code', 10, 20), done('lint', 20, 25), done('build', 25, 30),
      { name: 'tests', status: 'failed', startedAt: sec(30), finishedAt: sec(40) },
      { name: 'review/check', status: 'running', startedAt: sec(40), finishedAt: null },
      pending('docs'), pending('package'), pending('release'),
    ],
  };
  const text = (el: HTMLElement) => el.shadowRoot!.textContent!;

  it('shows « ▶ En cours », the duration, « 6 / 10 », « 1 en échec », the start time, a flamegraph row where tests carries ✕, the last three journal entries and « Ouvrir la page du run » (Run choisi)', async () => {
    setup({ get: () => of(story) });
    const el = await summary('<nexus-run-summary run-id="story"></nexus-run-summary>');
    const badges = el.shadowRoot!.querySelectorAll('span.pos-status');
    expect(badges).toHaveLength(1);
    expect(badges[0]!.textContent).toBe('▶ En cours');
    expect(text(el)).toContain('1 min 30 s');
    expect(text(el)).toContain('6 / 10');
    expect(text(el)).toContain('1 en échec');
    expect(text(el)).toContain(at.toLocaleTimeString('fr-FR'));
    const failed = el.shadowRoot!.querySelector('svg g.bar[data-name="tests"]')!;
    expect(failed).not.toBeNull();
    expect(failed.classList.contains('failed')).toBe(true);
    expect(failed.getAttribute('aria-label')).toContain('✕');
    const entries = [...el.shadowRoot!.querySelectorAll<HTMLElement>('.journal > li')];
    expect(entries).toHaveLength(3);
    expect(entries.map((li) => ['docs', 'package', 'release'].find((n) => li.textContent!.includes(n)))).toEqual(['docs', 'package', 'release']);
    expect([...el.shadowRoot!.querySelectorAll('a')].filter((a) => a.textContent!.trim() === 'Ouvrir la page du run').map((a) => a.getAttribute('href'))).toEqual(['runs/story']);
  });

  it('marks the failed step of its flamegraph row by the ✕ glyph, not by color only, and draws only the steps of the first level (Run avec étape en échec)', async () => {
    setup({ get: () => of(story) });
    const el = await summary('<nexus-run-summary run-id="story"></nexus-run-summary>');
    const failed = el.shadowRoot!.querySelector('svg g.bar[data-name="tests"]')!;
    expect(failed.getAttribute('aria-label')).toContain('✕ En échec');
    expect(failed.querySelector('title')!.textContent).toContain('✕');
    expect(el.shadowRoot!.querySelector('svg g.bar[data-name="build"]')).not.toBeNull();
    expect(el.shadowRoot!.querySelector('svg g.bar[data-name="review/check"]')).toBeNull();
  });

  it('shows « Aucun run choisi » and « Choisissez une ligne du tableau pour voir son résumé. » without a run-id (Aucun run choisi)', async () => {
    const execute = vi.fn(() => NEVER);
    setup();
    configure({ ...services(), followRun: { execute } as unknown as FollowRun });
    const el = await summary('<nexus-run-summary></nexus-run-summary>');
    expect(text(el)).toContain('Aucun run choisi');
    expect(text(el)).toContain('Choisissez une ligne du tableau pour voir son résumé.');
    expect(execute).not.toHaveBeenCalled();
  });

  it('subscribes only to the third run when the selection changes three times within 150 ms, and keeps its card in place (Parcours aux flèches)', async () => {
    const execute = vi.fn((id: string) => of<View<FollowedRun>>({ kind: 'ready', value: { run: { ...story, id }, requests: [] } }));
    setup();
    configure({ ...services(), followRun: { execute } as unknown as FollowRun });
    const el = await summary('<nexus-run-summary run-id="r1"></nexus-run-summary>');
    expect(execute.mock.calls.map(([id]) => id)).toEqual(['r1']);
    const card = el.shadowRoot!.firstElementChild;
    expect(card).not.toBeNull();
    execute.mockClear();
    const scheduler = virtualClock();
    scheduler.run(({ flush }) => {
      scheduler.schedule(() => el.setAttribute('run-id', 'r2'), 0);
      scheduler.schedule(() => el.setAttribute('run-id', 'r3'), 50);
      scheduler.schedule(() => el.setAttribute('run-id', 'r4'), 100);
      flush();
    });
    await frame();
    expect(execute.mock.calls.map(([id]) => id)).toEqual(['r4']);
    expect(el.shadowRoot!.firstElementChild).toBe(card);
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    setup();
    const el = await summary('<nexus-run-summary></nexus-run-summary>');
    const sheets = (customElements.get('nexus-run-summary') as unknown as { sheets: CSSStyleSheet[] }).sheets;
    expect(sheets).toContain(POSITRONIC_SHEET);
    expect(el.shadowRoot!.adoptedStyleSheets).toHaveLength(sheets.length);
    sheets.forEach((sheet, i) => expect(el.shadowRoot!.adoptedStyleSheets[i]).toBe(sheet));
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });
});

describe('the summary and the workflow of the run', () => {
  const editorLinks = (el: HTMLElement) => [...el.shadowRoot!.querySelectorAll<HTMLAnchorElement>('a[href^="editor?run="]')];

  it('links to the workflow of the run in the editor when the dashboard can read it', async () => {
    setup();
    const el = await summary('<nexus-run-summary run-id="r1"></nexus-run-summary>');
    expect(editorLinks(el).map((a) => a.getAttribute('href'))).toEqual(['editor?run=r1']);
  });

  it('encodes the identifier of the run in the link to the editor', async () => {
    setup({ get: () => of({ ...run, id: 'a b&c' }) });
    const el = await summary('<nexus-run-summary run-id="a b&c"></nexus-run-summary>');
    expect(editorLinks(el).map((a) => a.getAttribute('href'))).toEqual(['editor?run=a%20b%26c']);
  });

  it('offers no link to the editor when the dashboard cannot read the workflow, and keeps the link to the page of the run', async () => {
    setup({ get: () => of({ ...run, project: null, workflowReadable: false }) });
    const el = await summary('<nexus-run-summary run-id="r1"></nexus-run-summary>');
    expect(editorLinks(el)).toHaveLength(0);
    expect(el.shadowRoot!.querySelector('a[href="runs/r1"]')).not.toBeNull();
  });
});

describe('the flamegraph and its depth', () => {
  const nested: Run = {
    ...run, steps: [...run.steps, { name: 'sub/x', status: 'completed', startedAt: new Date(at.getTime() + 5000), finishedAt: new Date(at.getTime() + 6000) }],
  };
  const names = (node: HTMLElement) => [...node.querySelectorAll('svg g.bar')].map((g) => g.getAttribute('data-name'));

  it('draws the steps of every level without maxDepth', () => {
    expect(names(flameGraph(nested, clock.now(), 600))).toEqual(['deploy', 'build', 'test', 'sub/x']);
  });

  it('draws only the steps of the first level under the run with { maxDepth: 1 }', () => {
    expect(names(flameGraph(nested, clock.now(), 600, { maxDepth: 1 }))).toEqual(['deploy', 'build', 'test']);
  });
});

describe('subscriptions', () => {
  it('closes every connection when the elements leave the document', async () => {
    setup();
    const summaryEl = await summary('<nexus-run-list></nexus-run-list><nexus-run-summary run-id="r1"></nexus-run-summary><nexus-source-status></nexus-source-status>');
    expect(FakeEventSource.live.size).toBe(1);
    summaryEl.remove();
    expect(FakeEventSource.live.size).toBe(1);
    document.body.innerHTML = '';
    expect(FakeEventSource.live.size).toBe(0);
  });

  it('closes the subscription of the summary to its run when it leaves the document, and keeps the single connection of the page without opening another (Composant retiré)', async () => {
    let subscribed = 0;
    let closed = 0;
    setup({ get: (id) => new Observable<Run>((subscriber) => { subscribed++; subscriber.next({ ...run, id }); return () => { closed++; }; }) });
    const summaryEl = await summary('<nexus-run-list></nexus-run-list><nexus-run-summary run-id="r1"></nexus-run-summary>');
    expect(subscribed).toBe(1);
    expect(FakeEventSource.live.size).toBe(1);
    expect(FakeEventSource.created).toBe(1);
    summaryEl.remove();
    await frame();
    expect(closed).toBe(1);
    expect(FakeEventSource.live.size).toBe(1);
    expect(FakeEventSource.created).toBe(1);
  });

  it('opens one connection to both Mercure topics, shared by the runs and the requests feed', async () => {
    vi.stubGlobal('EventSource', FakeEventSource);
    try {
      const connection = setup();
      configureRequests(requestsBoard());
      expect(realtime()).toBe(connection);
      document.body.innerHTML = '<nexus-run-list></nexus-run-list>';
      await frame();
      const requests = requestsFeed().changes().subscribe();
      expect([...FakeEventSource.live].map((s) => s.url)).toEqual(['/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
      requests.unsubscribe();
      document.body.innerHTML = '';
      expect(FakeEventSource.live.size).toBe(0);
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe('the address of the Mercure hub', () => {
  // A fresh module graph: realtime() keeps its default connection in a module variable.
  async function defaultConnectionUrl(hub: string | null): Promise<string[]> {
    if (hub === null) document.documentElement.removeAttribute('data-mercure-hub');
    else document.documentElement.setAttribute('data-mercure-hub', hub);
    vi.stubGlobal('EventSource', FakeEventSource);
    vi.resetModules();
    try {
      const fresh = await import('./services');
      const subscription = fresh.realtime().messages().subscribe();
      const urls = [...FakeEventSource.live].map((s) => s.url);
      subscription.unsubscribe();
      return urls;
    } finally {
      vi.unstubAllGlobals();
      document.documentElement.removeAttribute('data-mercure-hub');
    }
  }

  it('opens the connection of the page at the default hub address carried by <html> (Adresse du hub par défaut)', async () => {
    expect(await defaultConnectionUrl('/.well-known/mercure')).toEqual(['/.well-known/mercure?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
  });

  it('opens the connection of the page at the configured hub address carried by <html> (Adresse du hub configurée)', async () => {
    expect(await defaultConnectionUrl('https://hub.example/.well-known/mercure')).toEqual(['https://hub.example/.well-known/mercure?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
  });

  it('falls back to /.well-known/mercure when <html> carries no hub address', async () => {
    expect(await defaultConnectionUrl(null)).toEqual(['/.well-known/mercure?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
  });
});

describe('<nexus-run-list> states', () => {
  it('shows a skeleton while the list loads, announced once and as busy', async () => {
    setup({ list: () => NEVER });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const status = el.shadowRoot!.querySelector('[role=status]')!;
    expect(status.getAttribute('aria-busy')).toBe('true');
    expect(status.textContent).toContain('Chargement des runs');
    expect(el.shadowRoot!.querySelectorAll('.skeleton-row')).toHaveLength(3);
    expect(el.shadowRoot!.querySelectorAll('.skeleton-row[aria-hidden="true"]')).toHaveLength(3);
  });

  it('says what to run when there is no run yet', async () => {
    setup({ list: () => of({ runs: [], total: 0 }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const text = el.shadowRoot!.querySelector('.empty')!.textContent!;
    expect(text).toContain("Aucun run pour l'instant");
    expect(el.shadowRoot!.querySelector('.empty code')!.textContent).toBe('awf run mon-workflow');
  });

  it('selects a run when its row is clicked, once per click even on the button', async () => {
    setup();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const selected = vi.fn();
    el.addEventListener('run-selected', (e) => selected((e as CustomEvent).detail));
    el.shadowRoot!.querySelector<HTMLElement>('tbody tr')!.click();
    expect(selected).toHaveBeenCalledTimes(1);
    await frame();
    el.shadowRoot!.querySelector<HTMLButtonElement>('button.run')!.click();
    expect(selected).toHaveBeenCalledTimes(2);
    await frame();
    expect(el.shadowRoot!.querySelector('tbody > tr[data-key="r1"][aria-selected="true"]')).not.toBeNull();
  });

  it('shows a skeleton in the summary while the chosen run loads, announced as busy', async () => {
    setup({ get: () => NEVER });
    const loading = await summary('<nexus-run-summary run-id="r1"></nexus-run-summary>');
    expect(loading.shadowRoot!.querySelector('[role=status][aria-busy="true"]')).not.toBeNull();
  });
});

describe('the project filter of <nexus-run-list>', () => {
  const runs: Run[] = [
    { ...run, id: 'a', workflow: 'flow-apply', project: 'park' },
    { ...run, id: 'b', workflow: 'apply-task', project: 'dash' },
    { ...run, id: 'c', workflow: 'orphan', project: null },
  ];
  const choose = (el: HTMLElement, value: string) => {
    const select = el.shadowRoot!.querySelector<HTMLSelectElement>('select[data-id="project-filter"]')!;
    select.value = value;
    select.dispatchEvent(new Event('change'));
  };

  it('lists the projects and keeps only the runs of the chosen one', async () => {
    setup({ list: () => of({ runs, total: runs.length }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const options = [...el.shadowRoot!.querySelectorAll('select[data-id="project-filter"] option')].map((o) => o.textContent);
    expect(options).toEqual(['Tous les projets', 'dash', 'park']);
    choose(el, 'park');
    const text = el.shadowRoot!.textContent!;
    expect(text).toContain('flow-apply');
    expect(text).not.toContain('apply-task');
    expect(text).not.toContain('orphan');
  });

  it('shows every run again on « Tous les projets »', async () => {
    setup({ list: () => of({ runs, total: runs.length }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    choose(el, 'park');
    choose(el, '');
    expect(el.shadowRoot!.textContent).toContain('orphan');
    expect(el.shadowRoot!.querySelectorAll('button.run')).toHaveLength(3);
  });

  it('offers no filter when no source knows a project', async () => {
    setup({ list: () => of({ runs: [{ ...run, project: null }], total: 1 }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(el.shadowRoot!.querySelector('select')).toBeNull();
  });
});

describe('the project of a run', () => {
  it('shows a Projet column when a run has a project', async () => {
    setup();
    const list = await mount('<nexus-run-list></nexus-run-list>');
    const headers = [...list.shadowRoot!.querySelectorAll('th')].map((h) => h.textContent);
    expect(headers).toEqual(['Workflow', 'Projet', 'Statut', 'Début', 'Durée', 'Détail']);
    expect(list.shadowRoot!.querySelector('tbody tr')!.textContent).toContain('park');
  });

  it('shows no empty Projet column when no run has a project', async () => {
    setup({ list: () => of({ runs: [{ ...run, project: null }], total: 1 }), get: () => of({ ...run, project: null }) });
    const list = await mount('<nexus-run-list></nexus-run-list>');
    expect([...list.shadowRoot!.querySelectorAll('th')].map((h) => h.textContent)).toEqual(['Workflow', 'Statut', 'Début', 'Durée', 'Détail']);
  });
});

describe('the page of a run', () => {
  it('opens from the « Ouvrir la page du run » link of the summary, which encodes the identifier of the run (Ouverture depuis le résumé)', async () => {
    setup({ get: () => of({ ...run, id: 'a b&c' }) });
    const el = await summary('<nexus-run-summary run-id="a b&c"></nexus-run-summary>');
    const links = [...el.shadowRoot!.querySelectorAll<HTMLAnchorElement>('a')].filter((a) => a.textContent!.trim() === 'Ouvrir la page du run');
    expect(links).toHaveLength(1);
    expect(links[0]!.getAttribute('href')).toBe('runs/a%20b%26c');
  });

  it('opens from each row of the list, by a link that does not select the row', async () => {
    setup();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const selected = vi.fn();
    el.addEventListener('run-selected', selected);
    const link = el.shadowRoot!.querySelector<HTMLAnchorElement>('tbody a.open-page')!;
    expect(link.textContent).toBe('Page du run');
    expect(link.getAttribute('href')).toBe('runs/r1');
    expect(link.getAttribute('aria-label')).toContain('deploy');
    link.addEventListener('click', (e) => e.preventDefault()); // jsdom ne navigue pas
    link.click();
    expect(selected).not.toHaveBeenCalled();
  });
});

/** The topics card of <nexus-overview> and its activity card (design.md, « La carte des sujets à traiter »). */
const topic = (el: HTMLElement, runId: string): HTMLElement => {
  const node = el.shadowRoot!.querySelector<HTMLElement>(`[data-key="${runId}"]`);
  expect(node, `the topic of the run ${runId}`).not.toBeNull();
  return node!;
};
const topics = (el: HTMLElement) => [...el.shadowRoot!.querySelectorAll<HTMLElement>('[data-key]')];
const focusable = (node: HTMLElement) => (node.matches('button, a') ? node : node.querySelector<HTMLElement>('button, a')!);
/** The deepest elements whose whole text is `text`. */
const findText = (el: HTMLElement, text: string) =>
  [...el.shadowRoot!.querySelectorAll<HTMLElement>('*')].filter((n) => n.textContent!.trim() === text && [...n.children].every((c) => c.textContent!.trim() !== text));
const requestsLink = (el: HTMLElement, text: string) => [...el.shadowRoot!.querySelectorAll<HTMLAnchorElement>('a')].filter((a) => a.textContent!.includes(text));
/** The `color` values that the adopted sheets give to a node, by the rules whose selector it matches. */
const adoptedColors = (el: HTMLElement, node: Element): string[] =>
  el.shadowRoot!.adoptedStyleSheets
    .flatMap((sheet) => [...sheet.cssRules])
    .filter((r): r is CSSStyleRule => 'selectorText' in r && selects(node, (r as CSSStyleRule).selectorText))
    .map((r) => r.style.getPropertyValue('color'));
/** `matches()`, where a selector that jsdom cannot parse (`:host`, a pseudo-element) counts as not matching. */
function selects(node: Element, selector: string): boolean {
  try {
    return node.matches(selector);
  } catch {
    return false;
  }
}
/** The requests board of the page, already read. */
async function openRequests(requests: readonly AgentRequest[]): Promise<void> {
  const b = new RequestsBoard({ listOpen: () => of(requests), answer: () => NEVER, resume: () => NEVER });
  configureRequests(b);
  await b.refresh();
}
const openRequest = (runId: string, n: number): AgentRequest => ({
  id: `${runId}/q${n}`, itemId: `i${n}`, runId, kind: 'decision', question: 'A ou B ?', options: [], recommended: null, resumeStep: 's', sequence: n,
  state: 'open', response: null, deadline: at, overdue: false,
});

describe('<nexus-overview> and a lost run', () => {
  it('lists it as a topic with its cause', async () => {
    const lost: Run = { ...run, id: 'gone', workflow: 'deploy', status: 'lost', steps: [], finishedAt: new Date(at.getTime() + 9000) };
    setup({ list: () => of({ runs: [lost], total: 1 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(topic(el, 'gone').textContent).toContain('? Run perdu');
  });
});

describe('<nexus-overview> and a run with an unknown outcome', () => {
  it('shows it as finished with its own label and glyph, neither failed nor a topic', async () => {
    const traced: Run = { ...run, id: 'traced', workflow: 'deploy', status: 'unknown', steps: [], finishedAt: new Date(at.getTime() + 9000) };
    setup({ list: () => of({ runs: [traced], total: 1 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(topics(el)).toHaveLength(0);
    expect(findText(el, '✓ Rien à traiter')).toHaveLength(1);
    expect(STATUS.unknown).toEqual({ glyph: '~', label: 'Issue inconnue' });
  });
});

describe('the topics card of <nexus-overview>', () => {
  const failed: Run = { ...run, id: 'f', workflow: 'apply-task', status: 'failed', finishedAt: new Date(at.getTime() + 9000) };
  const calm: Run = { ...run, id: 'ok', workflow: 'build', status: 'completed', finishedAt: new Date(at.getTime() + 4000), steps: [] };
  const ask: Run = { ...run, id: 'ask1', workflow: 'ask', status: 'failed', steps: [], finishedAt: new Date(at.getTime() + 9000) };

  it('shows « ✓ Rien à traiter » in --pos-ok, without an empty list, when no run is a topic and no request is open (Rien à traiter)', async () => {
    setup({ list: () => of({ runs: [calm], total: 1 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    const calmLine = findText(el, '✓ Rien à traiter');
    expect(calmLine).toHaveLength(1);
    expect(adoptedColors(el, calmLine[0]!)).toContain('var(--pos-ok)');
    expect(topics(el)).toHaveLength(0);
    expect([...el.shadowRoot!.querySelectorAll('ul, ol')].filter((l) => l.children.length === 0 && !l.closest('[hidden]'))).toHaveLength(0);
    expect(requestsLink(el, 'votre réponse')).toHaveLength(0);
  });

  it('lists the run with a failed step first, with « ✕ Étape en échec, run encore en cours », before a run longer than usual (Sujets triés)', async () => {
    const now = clock.now().getTime();
    const usual = (i: number): Run => ({
      ...run, id: `n${i}`, workflow: 'nightly', status: 'completed', startedAt: new Date(now - (i + 2) * 3600_000), finishedAt: new Date(now - (i + 2) * 3600_000 + 10_000), steps: [],
    });
    const slow: Run = { ...run, id: 'slow', workflow: 'nightly', status: 'running', startedAt: new Date(now - 60_000), finishedAt: null, steps: [] };
    setup({ list: () => of({ runs: [slow, run, usual(0), usual(1), usual(2)], total: 5 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(topics(el).map((n) => n.dataset['key'])).toEqual(['r1', 'slow']);
    expect(topic(el, 'r1').textContent).toContain('deploy (park)');
    expect(topic(el, 'r1').textContent).toContain('✕ Étape en échec, run encore en cours');
    expect(topic(el, 'slow').textContent).toContain("◷ Plus long que d'habitude");
    expect(findText(el, '✓ Rien à traiter')).toHaveLength(0);
  });

  it('emits run-selected, bubbling and composed, with the run of the topic clicked, and marks that topic current', async () => {
    setup({ list: () => of({ runs: [failed, run, calm], total: 3 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    const events: CustomEvent[] = [];
    const listen = (e: Event) => events.push(e as CustomEvent);
    document.addEventListener('run-selected', listen);
    try {
      focusable(topic(el, 'f')).click();
    } finally {
      document.removeEventListener('run-selected', listen);
    }
    expect(events).toHaveLength(1);
    expect(events[0]!.detail).toEqual({ runId: 'f' });
    expect(events[0]!.bubbles).toBe(true);
    expect(events[0]!.composed).toBe(true);
    expect(focusable(topic(el, 'f')).getAttribute('aria-current')).toBe('true');
    expect(focusable(topic(el, 'r1')).getAttribute('aria-current')).toBe('false');
  });

  it('shows only the line « 2 demandes attendent votre réponse », which leads to « À traiter », when no run is a topic and two requests are open (Aucun sujet, deux demandes ouvertes)', async () => {
    const requests = [openRequest('ask1', 1), openRequest('ask1', 2)];
    setup({ list: () => of({ runs: [ask, calm], total: 2 }) }, requests);
    await openRequests(requests);
    const el = await mount('<nexus-overview></nexus-overview>');
    const links = requestsLink(el, '2 demandes attendent votre réponse');
    expect(links).toHaveLength(1);
    expect(links[0]!.getAttribute('href')).toBe('requests');
    expect(topics(el)).toHaveLength(0);
    expect(el.shadowRoot!.textContent).not.toContain('Rien à traiter');
  });

  it('shows « 1 demande attend votre réponse » first, then the topic of the run, when a run has a failed step and a request is open (Sujets et demandes)', async () => {
    const requests = [openRequest('ask1', 1)];
    setup({ list: () => of({ runs: [ask, run], total: 2 }) }, requests);
    await openRequests(requests);
    const el = await mount('<nexus-overview></nexus-overview>');
    const links = requestsLink(el, '1 demande attend votre réponse');
    expect(links).toHaveLength(1);
    expect(links[0]!.getAttribute('href')).toBe('requests');
    expect(topics(el).map((n) => n.dataset['key'])).toEqual(['r1']);
    expect(links[0]!.compareDocumentPosition(topic(el, 'r1')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(el.shadowRoot!.textContent).not.toContain('Rien à traiter');
  });

  it('keeps the node and the focus of a topic across an emission', async () => {
    setup({ list: () => of({ runs: [failed, run], total: 2 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    const node = topic(el, 'f');
    focusable(node).focus();
    expect(el.shadowRoot!.activeElement).toBe(focusable(node));
    const es = [...FakeEventSource.live][0]!;
    es.onopen!(new Event('open')); // the connection turns to connected: a new emission of the overview
    await frame();
    expect(topic(el, 'f')).toBe(node);
    expect(el.shadowRoot!.activeElement).toBe(focusable(node));
  });

  it('explains a failed load and retries', async () => {
    let calls = 0;
    setup({ list: () => (++calls === 1 ? throwError(() => new GatewayUnreachableError()) : of({ runs: [calm], total: 1 })) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    el.shadowRoot!.querySelector<HTMLButtonElement>('[role=alert] button')!.click();
    await frame();
    expect(findText(el, '✓ Rien à traiter')).toHaveLength(1);
  });
});

describe('the activity card of <nexus-overview>', () => {
  it('shows the last six hours, the others at zero, and says that it is limited to the history returned by the API (Historique partiel)', async () => {
    const now = clock.now().getTime();
    const runs = Array.from({ length: 6 }, (_, i): Run => ({
      ...run, id: `a${i}`, workflow: `w${i}`, status: 'completed', startedAt: new Date(now - (i * 3600_000 + 60_000)), finishedAt: new Date(now - i * 3600_000), steps: [],
    }));
    setup({ list: () => of({ runs, total: 6 }) });
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    const cards = [...el.shadowRoot!.querySelectorAll<HTMLElement>('section.pos-card')].filter((c) => c.querySelector('h2')?.textContent!.trim() === '24 h');
    expect(cards).toHaveLength(1);
    const card = cards[0]!;
    expect(card.textContent).toMatch(/historique renvoyé par l'API/);
    // The text alternative of the chart: one row per hour, the hour in its header cell, the counts in its data cells.
    const rows = [...card.querySelectorAll('table tbody tr')];
    expect(rows).toHaveLength(24);
    rows.forEach((tr) => expect(tr.querySelector('th')).not.toBeNull());
    const counts = rows.map((tr) => [...tr.querySelectorAll('td')].map((td) => Number(td.textContent!.trim())));
    expect(counts.slice(0, 18).every((cells) => cells.length > 0 && cells.every((n) => n === 0))).toBe(true);
    expect(counts.slice(18).every((cells) => cells.includes(1))).toBe(true);
  });
});

describe('<nexus-overview> on the rendering base', () => {
  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    setup();
    await openRequests([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(RunOverviewElement.sheets).toContain(POSITRONIC_SHEET);
    expect(el.shadowRoot!.adoptedStyleSheets).toHaveLength(RunOverviewElement.sheets.length);
    RunOverviewElement.sheets.forEach((sheet, i) => expect(el.shadowRoot!.adoptedStyleSheets[i]).toBe(sheet));
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });
});

describe('a run suspended on a question', () => {
  const asked = (runId: string, state: AgentRequest['state']): AgentRequest => ({
    id: `${runId}/q1`, itemId: 'i', runId, kind: 'decision', question: 'A ou B ?', options: [], recommended: null, resumeStep: 's', sequence: 1,
    state, response: null, deadline: at, overdue: false,
  });
  const ask: Run = { ...run, id: 'ask1', workflow: 'ask', status: 'failed', steps: [], finishedAt: new Date(at.getTime() + 9000) };
  const answered: Run = { ...ask, id: 'ask0' };
  const failed: Run = { ...ask, id: 'boom', workflow: 'apply-task' };

  it('shows it in the run list as awaiting your answer, with a link to its question, and an answered one without a failure mark', async () => {
    setup({ list: () => of({ runs: [ask, answered, failed], total: 3 }) }, [asked('ask1', 'open'), asked('ask0', 'answered')]);
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const cells = [...el.shadowRoot!.querySelectorAll('tbody tr')].map((tr) => tr.querySelectorAll('td')[2]!);
    expect(cells[0]!.textContent).toContain('⏸ En attente de votre réponse');
    expect(cells[0]!.querySelector('a')!.getAttribute('href')).toBe('requests#ask1%2Fq1');
    expect(cells[1]!.textContent).toBe('↪ Question répondue');
    expect(cells[2]!.textContent).toBe('✕ En échec');
  });

  it('keeps the original status of the runs when the requests cannot be read', async () => {
    const full: RunsGateway = { list: () => of({ runs: [ask], total: 1 }), get: () => of(ask), source: () => of({ state: 'available', lastSyncAt: at, sources: [] }) };
    const connection = new MercureConnection('/hub', (u) => new FakeEventSource(u));
    const feed = new MercureFeed(connection);
    configure({ showRuns: new ShowRuns(full, feed, { listAll: () => throwError(() => new GatewayUnreachableError()) }), followRun: new FollowRun(full, feed, { listAll: () => throwError(() => new GatewayUnreachableError()) }), watchSource: new WatchSource(full, feed), clock, realtime: connection });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(el.shadowRoot!.querySelector('tbody td:nth-child(3)')!.textContent).toBe('✕ En échec');
  });

  it('leaves it out of the topics of the overview and counts its request in the line that leads to « À traiter »', async () => {
    setup({ list: () => of({ runs: [ask, answered], total: 2 }) }, [asked('ask1', 'open'), asked('ask0', 'answered')]);
    await openRequests([asked('ask1', 'open')]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(topics(el)).toHaveLength(0);
    const links = requestsLink(el, '1 demande attend votre réponse');
    expect(links).toHaveLength(1);
    expect(links[0]!.getAttribute('href')).toBe('requests');
  });

  it('keeps counting a failed run without a question as a topic', async () => {
    setup({ list: () => of({ runs: [ask, failed], total: 2 }) }, [asked('ask1', 'open')]);
    await openRequests([asked('ask1', 'open')]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(topics(el).map((n) => n.dataset['key'])).toEqual(['boom']);
    expect(topic(el, 'boom').textContent).toContain('✕ Run en échec');
  });
});

describe('the stat cards of <nexus-overview>', () => {
  const now = clock.now();
  const hoursAgo = (h: number) => new Date(now.getTime() - h * 3600_000);
  const LABELS = ['En cours', 'Attendent votre réponse', 'En échec, 24 h', 'Terminés, 24 h'];
  const done: Run = { ...run, id: 'done', workflow: 'build', status: 'completed', startedAt: hoursAgo(1), finishedAt: hoursAgo(0.5), steps: [] };
  const open = (runId: string, n: number): AgentRequest => ({
    id: `${runId}/q${n}`, itemId: `i${n}`, runId, kind: 'decision', question: 'A ou B ?', options: [], recommended: null, resumeStep: 's', sequence: n,
    state: 'open', response: null, deadline: at, overdue: false,
  });

  /** The requests board of the page, already read: the card « Attendent votre réponse » counts its open requests. */
  async function board(requests: readonly AgentRequest[]): Promise<void> {
    const b = new RequestsBoard({ listOpen: () => of(requests), answer: () => NEVER, resume: () => NEVER });
    configureRequests(b);
    await b.refresh();
  }

  const leaves = (card: Element) => [...card.querySelectorAll<HTMLElement>('*')].filter((n) => n.children.length === 0);
  const cards = (el: HTMLElement) => [...el.shadowRoot!.querySelectorAll<HTMLElement>('section.pos-card.pos-stat')];
  const label = (card: Element) => leaves(card).find((n) => LABELS.includes(n.textContent!.trim()));
  const stat = (el: HTMLElement, name: string): HTMLElement => {
    const found = cards(el).filter((c) => label(c)?.textContent!.trim() === name);
    expect(found).toHaveLength(1);
    return found[0]!;
  };
  const figureOf = (card: Element) => leaves(card).find((n) => /^\d+$/.test(n.textContent!.trim()));
  const figure = (el: HTMLElement, name: string) => figureOf(stat(el, name))?.textContent!.trim();
  const icon = (el: HTMLElement, name: string) => stat(el, name).querySelector<HTMLElement>('.pos-icon')!;

  it('shows 0 on « En échec, 24 h » with its icon box left on the accent when no run started in the last 24 hours failed or was lost (Aucun échec)', async () => {
    const oldFailure: Run = { ...run, id: 'old', status: 'failed', startedAt: hoursAgo(25), finishedAt: hoursAgo(24.5), steps: [] };
    const oldLoss: Run = { ...run, id: 'gone', status: 'lost', startedAt: hoursAgo(30), finishedAt: hoursAgo(29), steps: [] };
    setup({ list: () => of({ runs: [run, done, oldFailure, oldLoss], total: 4 }) });
    await board([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(cards(el).map((c) => label(c)?.textContent!.trim())).toEqual(LABELS);
    cards(el).forEach((c) => expect(c.querySelector('.pos-icon svg')).not.toBeNull());
    expect(figure(el, 'En cours')).toBe('1');
    expect(figure(el, 'Attendent votre réponse')).toBe('0');
    expect(figure(el, 'En échec, 24 h')).toBe('0');
    expect(figure(el, 'Terminés, 24 h')).toBe('1');
    expect(icon(el, 'En échec, 24 h').hasAttribute('data-tone')).toBe(false);
  });

  it('shows 1 on « En échec, 24 h » and turns its icon box to the alert tone when a run started two hours ago failed (Un échec)', async () => {
    const failed: Run = { ...run, id: 'f', status: 'failed', startedAt: hoursAgo(2), finishedAt: hoursAgo(1.9), steps: [] };
    setup({ list: () => of({ runs: [failed, done], total: 2 }) });
    await board([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(figure(el, 'En échec, 24 h')).toBe('1');
    expect(icon(el, 'En échec, 24 h').getAttribute('data-tone')).toBe('alert');
    LABELS.filter((l) => l !== 'En échec, 24 h').forEach((l) => expect(icon(el, l).hasAttribute('data-tone')).toBe(false));
  });

  it('counts 2 in « Attendent votre réponse » for one run with two open requests, which the run list shows on a single row (Deux demandes ouvertes sur un run)', async () => {
    const ask: Run = { ...run, id: 'ask1', workflow: 'ask', status: 'failed', startedAt: hoursAgo(1), finishedAt: hoursAgo(0.9), steps: [] };
    const requests = [open('ask1', 1), open('ask1', 2)];
    setup({ list: () => of({ runs: [ask], total: 1 }) }, requests);
    await board(requests);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(figure(el, 'Attendent votre réponse')).toBe('2');
    expect(figure(el, 'En échec, 24 h')).toBe('0');
    const list = await mount('<nexus-run-list></nexus-run-list>');
    const rows = [...list.shadowRoot!.querySelectorAll('tbody tr')];
    expect(rows).toHaveLength(1);
    expect(rows[0]!.textContent).toContain('En attente de votre réponse');
  });

  it('keeps every figure and marks each card « peut-être périmé » while the shell counter stays hidden when the connection is lost (Connexion perdue)', async () => {
    const original = Object.getOwnPropertyDescriptor(window, 'matchMedia');
    Object.defineProperty(window, 'matchMedia', {
      configurable: true, writable: true,
      value: (media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }),
    });
    try {
      const ask: Run = { ...run, id: 'ask1', workflow: 'ask', status: 'failed', startedAt: hoursAgo(1), finishedAt: hoursAgo(0.9), steps: [] };
      const requests = [open('ask1', 1), open('ask1', 2)];
      setup({ list: () => of({ runs: [run, done, ask], total: 3 }) }, requests);
      await board(requests);
      document.body.innerHTML = '<nexus-shell current="dashboard"></nexus-shell><nexus-overview></nexus-overview>';
      await frame();
      const shell = document.querySelector('nexus-shell')!;
      const el = document.querySelector<HTMLElement>('nexus-overview')!;
      const counter = () => shell.shadowRoot!.querySelector<HTMLElement>('.count')!;
      expect(FakeEventSource.live.size).toBe(1);
      const es = [...FakeEventSource.live][0]!;
      es.onopen!(new Event('open'));
      await frame();
      await frame();
      expect(figure(el, 'Attendent votre réponse')).toBe('2');
      expect(el.shadowRoot!.querySelector('.pos-stale')).toBeNull();
      expect(counter().hidden).toBe(false);
      expect(counter().textContent).toBe('2');
      const before = LABELS.map((l) => figure(el, l));

      es.onerror!(new Event('error'));
      await frame();
      await frame();
      expect(LABELS.map((l) => figure(el, l))).toEqual(before);
      LABELS.forEach((l) => {
        const card = stat(el, l);
        const stale = card.querySelectorAll<HTMLElement>('p.pos-stale');
        expect(stale).toHaveLength(1);
        expect(stale[0]!.textContent).toBe('peut-être périmé');
        expect(figureOf(card)!.compareDocumentPosition(stale[0]!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
      });
      expect(counter().hidden).toBe(true);
    } finally {
      if (original === undefined) delete (window as { matchMedia?: unknown }).matchMedia;
      else Object.defineProperty(window, 'matchMedia', original);
    }
  });

  it('says « sur les 200 derniers runs » under the label of the three run cards, and not on « Attendent votre réponse », when the API returns 200 runs of a total of 350 (Historique tronqué)', async () => {
    const runs = Array.from({ length: 200 }, (_, i): Run => ({ ...done, id: `d${i}` }));
    setup({ list: () => of({ runs, total: 350 }) });
    await board([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    ['En cours', 'En échec, 24 h', 'Terminés, 24 h'].forEach((l) => {
      const card = stat(el, l);
      const note = leaves(card).find((n) => n.textContent!.trim() === 'sur les 200 derniers runs');
      expect(note).toBeDefined();
      expect(label(card)!.compareDocumentPosition(note!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });
    expect(stat(el, 'Attendent votre réponse').textContent).not.toContain('derniers runs');
  });

  it('gives no mention of the last runs when the total equals the number of runs returned', async () => {
    setup({ list: () => of({ runs: [run, done], total: 2 }) });
    await board([]);
    const el = await mount('<nexus-overview></nexus-overview>');
    expect(cards(el)).toHaveLength(4);
    expect(el.shadowRoot!.textContent).not.toContain('derniers runs');
  });
});

describe('<nexus-source-status> card', () => {
  /** 09:00:00 in the local time of the test run, whatever its time zone. */
  const nine = new Date(2026, 9, 13, 9, 0, 0);
  const card = (el: Element) => el.shadowRoot!.querySelector<HTMLElement>('section.pos-card[role=status]')!;
  const line = (el: Element, key: string) => el.shadowRoot!.querySelector(`ul.sources > li[data-key="${key}"]`)!;
  const available = (): Source => ({
    state: 'available', lastSyncAt: nine,
    sources: [
      { name: 'states', state: 'available', lastSyncAt: nine },
      { name: 'serve', state: 'available', lastSyncAt: nine },
    ],
  });

  it('turns to alert and reads « ✕ Serveurs awf serve : indisponible » when that source becomes unavailable, without a reload (Source qui devient indisponible)', async () => {
    const source$ = new BehaviorSubject<Source>(available());
    setup({ source: () => source$ });
    const el = await mount('<nexus-source-status></nexus-source-status>');
    const section = card(el);
    const states = line(el, 'states');
    expect(section.dataset.state).toBe('ok');
    source$.next({ ...available(), sources: [available().sources[0]!, { name: 'serve', state: 'unavailable', lastSyncAt: null }] });
    await frame();
    expect(card(el)).toBe(section);
    expect(section.dataset.state).toBe('alert');
    expect(line(el, 'serve').textContent).toBe('✕ Serveurs awf serve : indisponible');
    expect(line(el, 'states')).toBe(states);
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });

  it('stays ok without a ✕ glyph and shows the last synchronisation at 09:00:00 when every source is available or disabled (Toutes les sources disponibles)', async () => {
    setup({
      source: () => of({
        state: 'available', lastSyncAt: nine,
        sources: [
          { name: 'states', state: 'available', lastSyncAt: nine },
          { name: 'otlp', state: 'disabled', lastSyncAt: null },
        ],
      }),
    });
    const el = await mount('<nexus-source-status></nexus-source-status>');
    const section = card(el);
    expect(section.dataset.state).toBe('ok');
    expect(section.querySelector('h2')!.textContent).toBe('Sources');
    expect(line(el, 'states').textContent).toBe("✓ Dossier d'états : disponible");
    expect(line(el, 'otlp').textContent).toBe('– Traces OpenTelemetry : désactivée');
    expect(section.textContent).not.toContain('✕');
    expect(section.querySelector('p.sync')!.textContent).toBe('Dernière synchronisation à 09:00:00');
  });

  it('says « jamais synchronisée » when the API answers with a null lastSyncAt (Jamais synchronisée)', async () => {
    setup({ source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) });
    const el = await mount('<nexus-source-status></nexus-source-status>');
    expect(card(el).querySelector('p.sync')!.textContent).toBe('jamais synchronisée');
    expect(el.shadowRoot!.querySelectorAll('ul.sources > li')).toHaveLength(0);
    expect(card(el).querySelector('p.realtime')).not.toBeNull();
  });

  it('turns to alert with an empty list and says what to do when the API does not answer', async () => {
    setup({ source: () => throwError(() => new GatewayUnreachableError()) });
    const el = await mount('<nexus-source-status></nexus-source-status>');
    expect(card(el).dataset.state).toBe('alert');
    expect(el.shadowRoot!.querySelectorAll('ul.sources > li')).toHaveLength(0);
    expect(card(el).querySelector('p.sync')!.textContent).toBe(
      "État inconnu : l'API du dashboard ne répond pas. Vérifiez que le serveur du tableau de bord tourne, puis rechargez la page.",
    );
  });

  it('reads « Temps réel : reconnexion en cours » when the realtime connection is lost (Coupure du flux)', async () => {
    const connection = setup();
    const el = await mount('<nexus-source-status></nexus-source-status>');
    const messages = connection.messages().subscribe(); // another component of the page opens the connection
    const es = [...FakeEventSource.live][0]!;
    es.onopen!(new Event('open'));
    await frame();
    expect(card(el).querySelector('p.realtime')!.textContent).toBe('Temps réel : connecté');
    es.onerror!(new Event('error'));
    await frame();
    expect(card(el).querySelector('p.realtime')!.textContent).toBe('Temps réel : reconnexion en cours');
    messages.unsubscribe();
  });
});

describe('<nexus-source-status> in compact form (sidebar rail)', () => {
  const nine = new Date(2026, 9, 13, 9, 0, 0);
  const tile = (el: Element) => el.shadowRoot!.querySelector<HTMLElement>('.tile.pos-icon');
  const compactCard = async (source: () => Observable<Source>): Promise<SourceStatusElement> => {
    setup({ source });
    return (await mount('<nexus-source-status compact></nexus-source-status>')) as SourceStatusElement;
  };

  it('shows a neutral focusable tile with a stroked icon, keeps the full card text in the DOM, and sums it up as « Sources : toutes disponibles · temps réel inactif »', async () => {
    const el = await compactCard(() => of({ state: 'available', lastSyncAt: nine, sources: [{ name: 'states', state: 'available', lastSyncAt: nine }, { name: 'otlp', state: 'disabled', lastSyncAt: null }] }));
    expect(tile(el)!.querySelector('svg')?.getAttribute('stroke')).toBe('currentColor');
    expect(tile(el)!.hasAttribute('data-tone')).toBe(false);
    expect(tile(el)!.getAttribute('tabindex')).toBe('0');
    expect(el.shadowRoot!.querySelectorAll('ul.sources > li')).toHaveLength(2);
    expect(el.shadowRoot!.querySelector('p.sync')!.textContent).toBe('Dernière synchronisation à 09:00:00');
    expect(el.shadowRoot!.querySelector('p.realtime')!.textContent).toBe('Temps réel : inactif');
    expect(el.summary).toBe('Sources : toutes disponibles · temps réel inactif');
    expect(tile(el)!.getAttribute('aria-label')).toBe(el.summary);
  });

  it('turns the tile to alert and names the unavailable source, « Sources : Serveurs awf serve indisponible », when a source is unavailable', async () => {
    const el = await compactCard(() => of({ state: 'available', lastSyncAt: nine, sources: [{ name: 'states', state: 'available', lastSyncAt: nine }, { name: 'serve', state: 'unavailable', lastSyncAt: null }] }));
    expect(tile(el)!.dataset.tone).toBe('alert');
    expect(el.summary).toBe('Sources : Serveurs awf serve indisponible · temps réel inactif');
  });

  it('turns the tile to alert and sums up « Sources : AWF indisponible » when AWF is unavailable', async () => {
    const el = await compactCard(() => of({ state: 'unavailable', lastSyncAt: null, sources: [] }));
    expect(tile(el)!.dataset.tone).toBe('alert');
    expect(el.summary).toBe('Sources : AWF indisponible · temps réel inactif');
  });

  it('turns the tile to alert and sums up « Sources : état inconnu » when the API does not answer', async () => {
    const el = await compactCard(() => throwError(() => new GatewayUnreachableError()));
    expect(tile(el)!.dataset.tone).toBe('alert');
    expect(el.summary).toBe('Sources : état inconnu · temps réel inactif');
  });

  it('leaves the tile out of the tab order once the card is no longer compact, and puts it back when it is again', async () => {
    const el = await compactCard(() => of({ state: 'available', lastSyncAt: nine, sources: [] }));
    el.removeAttribute('compact');
    expect(tile(el)!.hasAttribute('tabindex')).toBe(false);
    el.setAttribute('compact', '');
    expect(tile(el)!.getAttribute('tabindex')).toBe('0');
  });
});

describe('<nexus-source-status> on the rendering base', () => {
  it('adopts the sheets of its module, by identity, and renders no <style>', async () => {
    setup();
    const el = await mount('<nexus-source-status></nexus-source-status>');
    expect(SourceStatusElement.sheets.length).toBeGreaterThan(0);
    expect(el.shadowRoot!.adoptedStyleSheets).toHaveLength(SourceStatusElement.sheets.length);
    SourceStatusElement.sheets.forEach((sheet, i) => expect(el.shadowRoot!.adoptedStyleSheets[i]).toBe(sheet));
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });
});

describe('the table of <nexus-run-list>', () => {
  // jsdom has no CSS.escape: give it one, so that a render that reads an attribute of the focused node does not throw.
  beforeEach(() => vi.stubGlobal('CSS', { escape: (value: string) => value }));
  afterEach(() => vi.unstubAllGlobals());
  /** A run started `minutes` before 09:00, so that a list written most recent first stays sorted. */
  const runOf = (id: string, status: Run['status'], minutes: number, extra: Partial<Run> = {}): Run => ({
    ...run, id, workflow: `wf-${id}`, project: null, status, startedAt: new Date(at.getTime() - minutes * 60_000),
    finishedAt: status === 'running' || status === 'pending' ? null : at, steps: [], ...extra,
  });
  const tbody = (el: Element) => el.shadowRoot!.querySelector<HTMLTableSectionElement>('tbody')!;
  const rows = (el: Element) => [...el.shadowRoot!.querySelectorAll<HTMLTableRowElement>('tbody > tr')];
  const row = (el: Element, id: string) => el.shadowRoot!.querySelector<HTMLTableRowElement>(`tbody > tr[data-key="${id}"]`)!;
  const keys = (el: Element) => rows(el).map((tr) => tr.dataset.key);
  const chips = (el: Element) => [...el.shadowRoot!.querySelectorAll<HTMLButtonElement>('.pos-card-header button.pos-chip')];
  const chip = (el: Element, label: string) => chips(el).find((b) => b.textContent!.trim().endsWith(label))!;
  const ready = (runs: readonly Run[], origin: ShownRuns['origin']): View<ShownRuns> => ({ kind: 'ready', value: { runs, total: runs.length, origin } });

  /** The list of runs, driven by the test: each `next` is an emission of `ShowRuns`, with its origin. */
  const driven = () => {
    setup();
    const views$ = new Subject<View<ShownRuns>>();
    configure({ ...services(), showRuns: { execute: () => views$ } as unknown as ShowRuns });
    return views$;
  };
  /** Renders a read, then waits for the next frame, where `data-live` is set again. */
  const loaded = async (views$: Subject<View<ShownRuns>>, runs: readonly Run[]) => {
    const el = await mount('<nexus-run-list></nexus-run-list>');
    views$.next(ready(runs, 'read'));
    await frame();
    await frame();
    return el;
  };

  it('shows one keyed row per run, most recent first, with its status badge and its data-status (Chargement)', async () => {
    const runs = [runOf('r3', 'running', 1), runOf('r2', 'failed', 2), runOf('r1', 'completed', 3)];
    setup({ list: () => of({ runs, total: runs.length }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(keys(el)).toEqual(['r3', 'r2', 'r1']);
    expect(row(el, 'r3').dataset.status).toBe('status-running');
    expect(row(el, 'r2').dataset.status).toBe('status-failed');
    const badge = row(el, 'r3').querySelector('span.pos-status')!;
    expect(badge.classList.contains('status-running')).toBe(true);
    expect(badge.textContent).toBe('▶ En cours');
    expect(el.shadowRoot!.querySelector('tbody [data-id]')).toBeNull();
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    setup();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    expect(RunListElement.sheets).toContain(POSITRONIC_SHEET);
    expect(el.shadowRoot!.adoptedStyleSheets).toHaveLength(RunListElement.sheets.length);
    RunListElement.sheets.forEach((sheet, i) => expect(el.shadowRoot!.adoptedStyleSheets[i]).toBe(sheet));
    expect(el.shadowRoot!.querySelector('style')).toBeNull();
  });

  it('renders the twenty runs of the load without data-live on the <tbody>, then sets it on the next frame (Chargement sans cascade)', async () => {
    const views$ = driven();
    const el = await mount('<nexus-run-list></nexus-run-list>');
    views$.next(ready(Array.from({ length: 20 }, (_, i) => runOf(`r${i}`, 'running', i)), 'read'));
    await frame();
    expect(rows(el)).toHaveLength(20);
    expect(tbody(el).hasAttribute('data-live')).toBe(false);
    expect(el.shadowRoot!.querySelector('tbody > tr.flash')).toBeNull();
    await frame();
    expect(tbody(el).hasAttribute('data-live')).toBe(true);
  });

  it('removes data-live while it renders a read again after a cut, and flashes no row whose status the read changes (Relecture sans cascade)', async () => {
    const views$ = driven();
    const before = [runOf('r3', 'running', 3), runOf('r2', 'running', 4), runOf('r1', 'running', 5)];
    const el = await loaded(views$, before);
    expect(tbody(el).hasAttribute('data-live')).toBe(true);
    const kept = row(el, 'r1');
    const added = [runOf('n3', 'running', 0), runOf('n2', 'running', 1), runOf('n1', 'running', 2)];
    views$.next(ready([...added, before[0]!, before[1]!, { ...before[2]!, status: 'completed' }], 'read'));
    await frame();
    expect(keys(el)).toEqual(['n3', 'n2', 'n1', 'r3', 'r2', 'r1']);
    expect(tbody(el).hasAttribute('data-live')).toBe(false);
    expect(row(el, 'r1')).toBe(kept);
    expect(kept.dataset.status).toBe('status-completed');
    expect(el.shadowRoot!.querySelector('tbody > tr.flash')).toBeNull();
    await frame();
    expect(tbody(el).hasAttribute('data-live')).toBe(true);
  });

  it('flashes only the row of a run that finishes in real time, until its animation ends (Statut modifié en temps réel)', async () => {
    const views$ = driven();
    const before = [runOf('r2', 'running', 1), runOf('r1', 'running', 2)];
    const el = await loaded(views$, before);
    views$.next(ready([before[0]!, { ...before[1]!, status: 'completed' }], 'event'));
    await frame();
    expect(row(el, 'r1').classList.contains('flash')).toBe(true);
    expect(row(el, 'r1').querySelector('span.pos-status')!.textContent).toBe('✓ Terminé');
    expect(row(el, 'r2').classList.contains('flash')).toBe(false);
    row(el, 'r1').dispatchEvent(new Event('animationend'));
    expect(row(el, 'r1').classList.contains('flash')).toBe(false);
  });

  it('still flashes the row whose status changes in real time when reduced motion is on (Mouvement réduit au temps réel)', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('reduce'), media: query, addEventListener() {}, removeEventListener() {} }));
    const views$ = driven();
    const before = [runOf('r2', 'running', 1), runOf('r1', 'running', 2)];
    const el = await loaded(views$, before);
    views$.next(ready([runOf('r3', 'running', 0), before[0]!, { ...before[1]!, status: 'completed' }], 'event'));
    await frame();
    expect(tbody(el).hasAttribute('data-live')).toBe(true);
    expect(row(el, 'r1').classList.contains('flash')).toBe(true);
    expect(row(el, 'r3').classList.contains('flash')).toBe(false);
  });

  it('keeps the three rows and the focus on the second when an event changes the third and adds a run at the top (Ligne conservée)', async () => {
    const views$ = driven();
    const before = [runOf('r3', 'running', 1), runOf('r2', 'running', 2), runOf('r1', 'running', 3)];
    const el = await loaded(views$, before);
    const nodes = rows(el);
    const target = nodes[1]!.querySelector<HTMLElement>('button')!;
    target.focus();
    views$.next(ready([before[0]!, before[1]!, { ...before[2]!, status: 'completed' }], 'event'));
    await frame();
    views$.next(ready([runOf('r4', 'running', 0), before[0]!, before[1]!, { ...before[2]!, status: 'completed' }], 'event'));
    await frame();
    expect(keys(el)).toEqual(['r4', 'r3', 'r2', 'r1']);
    expect(rows(el).slice(1)).toEqual(nodes);
    rows(el).slice(1).forEach((tr, i) => expect(tr).toBe(nodes[i]));
    expect(el.shadowRoot!.activeElement).toBe(target);
  });

  it('offers « Tous », « En cours », « À répondre », « En échec » and « Terminés » in the header of the card, « Tous » pressed first', async () => {
    setup({ list: () => of({ runs: [runOf('r1', 'running', 1)], total: 1 }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const labels = chips(el).map((b) => b.textContent!.trim());
    ['Tous', 'En cours', 'À répondre', 'En échec', 'Terminés'].forEach((label, i) => expect(labels[i]).toMatch(new RegExp(`${label}$`)));
    expect(labels).toHaveLength(5);
    expect(chips(el).map((b) => b.getAttribute('aria-pressed'))).toEqual(['true', 'false', 'false', 'false', 'false']);
  });

  it('keeps only the failed and lost runs without a request on « ✕ En échec », and presses that chip alone (Filtre par statut)', async () => {
    const asked = { id: 'q1', state: 'open' as const };
    const runs = [
      runOf('run', 'running', 1), runOf('fail', 'failed', 2), runOf('lost', 'lost', 3),
      runOf('ask', 'failed', 4, { request: asked }), runOf('done', 'completed', 5), runOf('stop', 'cancelled', 6),
    ];
    setup({ list: () => of({ runs, total: runs.length }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    chip(el, 'En échec').click();
    await frame();
    expect(keys(el)).toEqual(['fail', 'lost']);
    expect(chip(el, 'En échec').getAttribute('aria-pressed')).toBe('true');
    chips(el).filter((b) => b !== chip(el, 'En échec')).forEach((b) => expect(b.getAttribute('aria-pressed')).toBe('false'));
    chip(el, 'Tous').click();
    await frame();
    expect(keys(el)).toEqual(['run', 'fail', 'lost', 'ask', 'done', 'stop']);
  });

  it('selects the second row on the down arrow from the first, in place, and emits run-selected for it (Sélection aux flèches)', async () => {
    const runs = [runOf('r3', 'running', 1), runOf('r2', 'running', 2), runOf('r1', 'running', 3)];
    setup({ list: () => of({ runs, total: runs.length }) });
    const el = await mount('<nexus-run-list></nexus-run-list>');
    const selected = vi.fn();
    el.addEventListener('run-selected', (e) => selected((e as CustomEvent).detail));
    const nodes = rows(el);
    nodes[0]!.click();
    await frame();
    const from = nodes[0]!.querySelector<HTMLElement>('button') ?? nodes[0]!;
    from.focus();
    from.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, composed: true }));
    await frame();
    expect(selected).toHaveBeenLastCalledWith({ runId: 'r2' });
    expect(rows(el)).toEqual(nodes);
    rows(el).forEach((tr, i) => expect(tr).toBe(nodes[i]));
    expect(nodes.map((tr) => tr.getAttribute('aria-selected'))).toEqual(['false', 'true', 'false']);
    expect(el.shadowRoot!.querySelector('tbody > tr.flash')).toBeNull();
  });
});
