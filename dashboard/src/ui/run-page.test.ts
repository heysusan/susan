// @vitest-environment jsdom
import { type Observable, of, Subject, throwError } from 'rxjs';
import { GatewayRejectedError, RunNotFoundError } from '../application/errors';
import type { RunControlGateway } from '../application/run-control';
import { ShowRunWorkflow } from '../application/run-workflow';
import type { Workflow } from '../domain/workflow';
import type { RunsGateway } from '../application/ports';
import { type FollowedRun, FollowRun, ShowRuns, type View, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { Run } from '../domain/run';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { RunPageElement } from './run-page';
import { configure, realtime, type Services, services } from './services';
import './index';

/** The control starts with a decorative icon, then a label that names it. */
const expectIconFirst = (el: Element): void => {
  const [icon, label] = [...el.children];
  expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]'), el.textContent!).toBe(true);
  expect(icon?.querySelector('svg'), el.textContent!).not.toBeNull();
  expect(label?.textContent?.trim(), el.textContent!).not.toBe('');
};

const t = (s: number) => new Date(Date.UTC(2026, 10, 16, 17, 0, s));
const run: Run = {
  id: 'r1', workflow: 'apply-change', project: 'local', workflowReadable: true, status: 'failed', requestedAt: t(0), startedAt: t(2), finishedAt: t(40), exitCode: 1,
  steps: [
    { name: 'plan', status: 'completed', startedAt: t(3), finishedAt: t(10) },
    { name: 'call-check', status: 'completed', startedAt: t(10), finishedAt: t(30) },
    { name: 'check/lint', status: 'completed', startedAt: t(11), finishedAt: t(12) },
    { name: 'check/test', status: 'failed', startedAt: t(12), finishedAt: t(29) },
    { name: 'ship', status: 'pending', startedAt: null, finishedAt: null },
  ],
};
const question: AgentRequest = {
  id: 'r1/check', itemId: 'i', runId: 'r1', kind: 'decision', question: 'Quelle option ?', options: ['A', 'B'], recommended: 'A',
  resumeStep: 'check', sequence: 1, state: 'answered', response: 'B', deadline: t(3600), overdue: false,
};

class FakeEventSource implements EventSourceLike {
  readyState = 1;
  onopen = null;
  onerror = null;
  constructor(readonly url: string) {}
  addEventListener(): void {}
  close(): void {}
}

const definition: Workflow = {
  meta: { name: 'apply-change' }, initial: 'plan', inputs: [],
  steps: {
    plan: { type: 'agent', provider: 'claude', on_success: 'call-check' },
    'call-check': { type: 'call_workflow', workflow: 'check', on_success: 'ship' },
    ship: { type: 'step', command: 'bash scripts/ship.sh', on_success: 'done' },
    ask: { type: 'operation', operation: 'nexus.ask', on_success: 'done' },
    done: { type: 'terminal', status: 'success' },
  },
};

function setup(get: RunsGateway['get'], requests: readonly AgentRequest[] = [], workflow: Workflow | null = definition) {
  const gateway: RunsGateway = { list: () => of({ runs: [], total: 0 }), get, source: () => of({ state: 'available', lastSyncAt: t(0), sources: [] }) };
  const connection = new MercureConnection('/hub', (u) => new FakeEventSource(u));
  const feed = new MercureFeed(connection);
  const reqs = { listAll: () => of(requests) };
  configure({ showRuns: new ShowRuns(gateway, feed, reqs), followRun: new FollowRun(gateway, feed, reqs), watchSource: new WatchSource(gateway, feed), clock: { now: () => t(100) }, realtime: connection,
    runWorkflows: new ShowRunWorkflow({ workflowOf: () => (workflow === null
      ? throwError(() => new GatewayRejectedError(404, 'workflow_not_found'))
      : of({ workflow, project: 'local', workflowName: 'apply-change', retrievedAt: t(0), omittedFields: [], stepStates: {} })) }) });
  return connection;
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const mount = async (id: string) => {
  document.body.innerHTML = `<nexus-run-page run-id="${id}"></nexus-run-page>`;
  await frame();
  return document.body.firstElementChild!.shadowRoot!;
};

/** The text of every rule of the sheets adopted by the shadow root. */
const adoptedCss = (root: ShadowRoot) => root.adoptedStyleSheets.flatMap((sheet) => [...sheet.cssRules].map((r) => r.cssText)).join('\n');
function tabsOf(root: ShadowRoot): HTMLElement & { tabs: readonly { id: string; label: string }[] } {
  const tabs = root.querySelector<HTMLElement & { tabs: readonly { id: string; label: string }[] }>('pos-tabs');
  expect(tabs, 'the <pos-tabs> of the page').not.toBeNull();
  return tabs!;
}
/** The shell ends the transition of its sidebar: it emits shell-resized, bubbling and composed. */
const shellResized = () => document.dispatchEvent(new CustomEvent('shell-resized', { bubbles: true, composed: true }));
/** Counts the nodes matching `selector` that are inserted in `root` from now on. */
function inserted(root: ShadowRoot, selector: string): () => number {
  let count = 0;
  const observer = new MutationObserver((records) => {
    for (const record of records) {
      for (const node of record.addedNodes) {
        if (node instanceof Element) count += (node.matches(selector) ? 1 : 0) + node.querySelectorAll(selector).length;
      }
    }
  });
  observer.observe(root, { childList: true, subtree: true });
  return () => {
    observer.takeRecords().forEach((record) => record.addedNodes.forEach((node) => {
      if (node instanceof Element) count += (node.matches(selector) ? 1 : 0) + node.querySelectorAll(selector).length;
    }));
    observer.disconnect();
    return count;
  };
}

beforeEach(() => history.replaceState(null, '', location.pathname));

describe('<nexus-run-page>', () => {
  it('follows the run on the realtime connection of the page, the one given to configure', async () => {
    const connection = setup(() => of(run));
    await mount('r1');
    expect(realtime()).toBe(connection);
  });

  it('heads the page with the status in a glyph and words, the duration, the project and a meta line, and links the workflow', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    expect(root.querySelector('h2')!.textContent).toBe('apply-change : ✕ En échec');
    expect(root.querySelector('.facts')!.textContent).toContain('local');
    expect(root.querySelector('.facts')!.textContent).toContain('38 s');
    expect(root.querySelector('.meta')!.textContent).toContain('r1');
    expect(root.querySelector<HTMLAnchorElement>('a.link')!.getAttribute('href')).toBe('editor?run=r1');
    expect(root.querySelector<HTMLAnchorElement>('a.back')!.getAttribute('href')).toBe('./');
  });

  it('heads a run cancelled for budget with « Annulé · budget » (Card of an item stopped for budget)', async () => {
    setup(() => of({ ...run, status: 'cancelled', cancelCause: 'budget' }));
    const root = await mount('r1');
    expect(root.querySelector('h2')!.textContent).toBe('apply-change : – Annulé · budget');
  });

  it('draws the flamegraph with one focusable bar per timed step, a failed one marked by a glyph, the run on top', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    const svg = root.querySelector('svg.flame')!;
    expect(svg.querySelector('title')!.textContent).toBeTruthy();
    expect(svg.querySelector('desc')!.textContent).toContain('sous-workflow');
    const bars = [...svg.querySelectorAll<SVGGElement>('g.bar')];
    expect(bars.map((b) => b.dataset['name'])).toEqual(['apply-change', 'plan', 'call-check', 'check/lint', 'check/test']);
    expect(bars.every((b) => b.getAttribute('tabindex') === '0')).toBe(true);
    const failed = bars[4]!;
    expect(failed.classList).toContain('failed');
    expect(failed.getAttribute('aria-label')).toContain('✕ En échec');
    // check/lint ne dure qu'une seconde : pas de libellé dans sa barre, le détail apparaît au focus
    expect(bars[3]!.querySelector('text')).toBeNull();
    bars[3]!.dispatchEvent(new FocusEvent('focus'));
    expect(root.querySelector('.flame-detail')!.textContent).toContain('check/lint');
    expect(root.querySelector('.untimed')!.textContent).toContain('ship');
    const rows = [...root.querySelectorAll('.flame-table tbody tr')];
    expect(rows).toHaveLength(4);
  });

  it('places the steps of a sub-workflow one row below the steps of the workflow', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    const y = (name: string) => Number(root.querySelector(`g.bar[data-name="${name}"] rect`)!.getAttribute('y'));
    expect(y('plan')).toBeGreaterThan(y('apply-change'));
    expect(y('call-check')).toBe(y('plan'));
    expect(y('check/lint')).toBeGreaterThan(y('plan'));
  });

  it('shows the cost of the run in a nexus-cost-detail bound to the run (scenario « Cost on the run page and on a card »)', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    const detail = root.querySelector('nexus-cost-detail');
    expect(detail, 'the <nexus-cost-detail> of the run page').not.toBeNull();
    expect(detail!.getAttribute('run')).toBe('r1');
  });

  it('says why there is no flamegraph when no step has a time', async () => {
    setup(() => of({ ...run, steps: [] }));
    const root = await mount('r1');
    expect(root.querySelector('svg.flame')).toBeNull();
    expect(root.querySelector('.flame-note')!.textContent).toContain('aucune étape');
  });

  it('draws the actors of the workflow as lifelines and its steps as messages, with an alternative list in the same order', async () => {
    setup(() => of({ ...run, resumedBy: { run: 'r2', requestedAt: t(60) } }), [question]);
    const root = await mount('r1');
    const svg = root.querySelector('svg.sequence')!;
    expect([...svg.querySelectorAll('.actor > text')].map((n) => n.textContent)).toEqual(['Personne', 'awf', 'Agent claude', 'Sous-workflow check']);
    const messages = [...svg.querySelectorAll<SVGGElement>('g.message')];
    const items = [...root.querySelectorAll('.sequence-list li')].map((li) => li.textContent ?? '');
    expect(items).toHaveLength(messages.length);
    expect(items[1]).toContain('awf → Agent claude : plan');
    expect(items[2]).toContain('Agent claude → awf : ✓ plan : terminé, 7 s → call-check');
    expect(items.join('\n')).toContain('Personne → awf : Réponse : B');
    expect(root.querySelector('.sequence-list li:last-child a')!.getAttribute('href')).toBe('runs/r2');
    expect(messages.every((m) => m.getAttribute('tabindex') === '0')).toBe(true);
    expect(root.querySelector('.sequence-note')!.textContent).toContain('ask'); // non atteinte
  });

  it('falls back on the steps alone when the definition of the workflow cannot be read, and says so', async () => {
    setup(() => of(run), [], null);
    const root = await mount('r1');
    expect([...root.querySelectorAll('svg.sequence .actor > text')].map((n) => n.textContent)).toEqual(['awf', 'Étapes', 'Sous-workflow check']);
    expect(root.querySelector('.sequence-note')!.textContent).toContain('ne se lit pas');
  });

  it('keeps the journal of the run under the diagrams', async () => {
    setup(() => of(run), [question]);
    const root = await mount('r1');
    expect(root.querySelector('.journal')).not.toBeNull();
    expect(root.querySelector('.journal')!.textContent).toContain('Quelle option ?');
  });

  it('shows the output of a failed step as preformatted text, and the push of the run', async () => {
    const failed: Run = { ...run, status: 'failed', steps: [{ name: 'init', status: 'failed', startedAt: run.startedAt, finishedAt: run.startedAt, output: 'line 1\n<b>line 2</b>' }],
      push: { status: 'rejected', branch: 'feature/y', commit: 'ab12cd3ef' }, failure: { reason: 'BranchPushRejected', message: 'La forge a refusé le push de la branche feature/y.' } };
    setup(() => of(failed), []);
    const root = await mount('r1');
    const out = root.querySelector('.journal pre.step-output');
    expect(out?.textContent).toBe('line 1\n<b>line 2</b>');
    expect(root.querySelector('.journal b')).toBeNull();
    expect(root.querySelector('style')).toBeNull();
    expect(adoptedCss(root)).toContain('white-space: pre-wrap');
    const journal = root.querySelector('.journal')!.textContent ?? '';
    expect(journal).toContain('feature/y');
    expect(journal).toContain('La forge a refusé le push');
    expect(journal).not.toContain("Échec avant le démarrage d'awf");
  });

  it('says that an unknown run is not found, with the way back to the list', async () => {
    setup(() => throwError(() => new RunNotFoundError('nope')));
    const root = await mount('nope');
    expect(root.querySelector('[role=alert]')!.textContent).toContain("n'a pas été trouvé");
    expect(root.querySelector<HTMLAnchorElement>('a.back')!.getAttribute('href')).toBe('./');
  });

  it('keeps the unfolded tables and the keyboard focus on a node of the diagram when shell-resized draws it again', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    root.querySelector<HTMLDetailsElement>('details.alt')!.open = true;
    const before = root.querySelector<SVGGElement>('g.bar[data-name="plan"]')!;
    before.focus();
    shellResized();
    await frame();
    const after = root.querySelector<SVGGElement>('g.bar[data-name="plan"]')!;
    expect(after).not.toBe(before); // D3 drew the flamegraph again
    expect(root.querySelector<HTMLDetailsElement>('details.alt')!.open).toBe(true);
    expect(root.activeElement).toBe(after);
  });

  it('keeps the keyboard focus on a message of the sequence diagram when shell-resized draws it again', async () => {
    setup(() => of(run), [question]);
    const root = await mount('r1');
    tabsOf(root).shadowRoot!.querySelector<HTMLButtonElement>('[role="tab"][data-id="sequence"]')!.click();
    await frame();
    const message = root.querySelector<SVGGElement>('svg.sequence g.message[data-key]')!;
    const key = message.getAttribute('data-key');
    message.focus();
    shellResized();
    await frame();
    expect(root.activeElement).not.toBe(message);
    expect((root.activeElement as SVGGElement | null)?.getAttribute('data-key')).toBe(key);
  });

  it('puts the flamegraph, the sequence diagram, the journal and the conversation in four tabs linked to their anchors, the flamegraph shown first', async () => {
    setup(() => of(run), [question]);
    const root = await mount('r1');
    const tabs = tabsOf(root);
    expect(tabs.tabs.map((tab) => tab.id)).toEqual(['flamegraph', 'sequence', 'journal', 'conversation']);
    expect(tabs.tabs.map((tab) => tab.label)).toEqual(['Flamegraph', 'Diagramme de séquence', 'Journal', 'Conversation']);
    expect(tabs.getAttribute('selected')).toBe('flamegraph');
    // jsdom resolves `:scope >` to nothing inside a shadow root: look up the direct child by its slot instead.
    const panel = (slot: string): Element | undefined => [...tabs.children].find((e) => e.getAttribute('slot') === slot);
    expect(panel('flamegraph')?.querySelector('svg.flame')).not.toBeNull();
    expect(panel('sequence')?.querySelector('svg.sequence')).not.toBeNull();
    expect(panel('journal')?.querySelector('.journal')).not.toBeNull();
    expect(panel('conversation')?.querySelector('nexus-run-conversation')?.getAttribute('run-id')).toBe('r1');
  });

  it('opens the Conversation tab and shows its panel from a link to #conversation (Lien profond vers la conversation)', async () => {
    history.replaceState(null, '', '#conversation');
    setup(() => of(run), [question]);
    const root = await mount('r1');
    const tabs = tabsOf(root);
    expect(tabs.getAttribute('selected')).toBe('conversation');
    const selected = tabs.shadowRoot!.querySelector('[role="tab"][aria-selected="true"]')!;
    expect(selected.textContent).toBe('Conversation');
    const panels = [...tabs.shadowRoot!.querySelectorAll<HTMLElement>('[role="tabpanel"]')];
    const conversation = panels.find((panel) => panel.querySelector('slot')!.getAttribute('name') === 'conversation');
    expect(conversation, 'the panel of the Conversation tab').toBeDefined();
    expect(conversation!.hidden).toBe(false);
    expect(panels.filter((panel) => !panel.hidden)).toEqual([conversation]);
  });

  it('moves between the four tabs with the arrow keys, from the journal to the conversation and around to the flamegraph', async () => {
    history.replaceState(null, '', '#journal');
    setup(() => of(run), [question]);
    const root = await mount('r1');
    const tabs = tabsOf(root);
    const tab = (id: string) => tabs.shadowRoot!.querySelector<HTMLButtonElement>(`[role="tab"][data-id="${id}"]`)!;
    const press = (target: HTMLElement, key: string) => target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, composed: true }));

    press(tab('journal'), 'ArrowRight');
    expect(tabs.getAttribute('selected')).toBe('conversation');
    expect(tabs.shadowRoot!.activeElement).toBe(tab('conversation'));
    press(tab('conversation'), 'ArrowRight');
    expect(tabs.getAttribute('selected')).toBe('flamegraph');
    press(tab('flamegraph'), 'ArrowLeft');
    expect(tabs.getAttribute('selected')).toBe('conversation');
    press(tab('conversation'), 'ArrowLeft');
    expect(tabs.getAttribute('selected')).toBe('journal');
  });

  it('opens the Journal tab and shows its panel from a link to #journal (Lien profond vers le journal)', async () => {
    history.replaceState(null, '', '#journal');
    setup(() => of(run), [question]);
    const root = await mount('r1');
    const tabs = tabsOf(root);
    expect(tabs.getAttribute('selected')).toBe('journal');
    const selected = tabs.shadowRoot!.querySelector('[role="tab"][aria-selected="true"]')!;
    expect(selected.textContent).toBe('Journal');
    tabs.shadowRoot!.querySelectorAll('[role="tab"]').forEach(expectIconFirst);
    const panels = [...tabs.shadowRoot!.querySelectorAll<HTMLElement>('[role="tabpanel"]')];
    const journal = panels.find((panel) => panel.querySelector('slot')!.getAttribute('name') === 'journal')!;
    expect(journal.hidden).toBe(false);
    expect(panels.filter((panel) => !panel.hidden)).toEqual([journal]);
  });

  it('emits tab-change with the id of the tab when the person changes tab', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    const changes: unknown[] = [];
    document.addEventListener('tab-change', (e) => changes.push((e as CustomEvent).detail), { once: true });
    tabsOf(root).shadowRoot!.querySelector<HTMLButtonElement>('[role="tab"][data-id="sequence"]')!.click();
    expect(changes).toEqual([{ id: 'sequence' }]);
    expect(location.hash).toBe('#sequence');
  });

  it('draws the diagrams again once per shell-resized, and not before it (Redessin après le repli de la barre)', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    await frame();
    const flames = inserted(root, 'svg.flame');
    const sequences = inserted(root, 'svg.sequence');
    shellResized();
    await frame();
    expect(flames()).toBe(1);
    expect(sequences()).toBe(1);
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    setup(() => of(run));
    const root = await mount('r1');
    expect(RunPageElement.sheets).toContain(POSITRONIC_SHEET);
    expect(root.adoptedStyleSheets).toHaveLength(RunPageElement.sheets.length);
    RunPageElement.sheets.forEach((sheet, i) => expect(root.adoptedStyleSheets[i]).toBe(sheet));
    expect(root.querySelector('style')).toBeNull();
  });

  it('heads the page with a card, and keeps the card, the tabs and the journal entries in place on a new emission of the run', async () => {
    setup(() => of(run));
    const views$ = new Subject<View<FollowedRun>>();
    configure({ ...services(), followRun: { execute: () => views$ } as unknown as FollowRun });
    const root = await mount('r1');
    views$.next({ kind: 'ready', value: { run: { ...run, status: 'running', finishedAt: null }, requests: [question] } });
    await frame();
    const card = root.querySelector('h2')!.closest('.pos-card')!;
    expect(card).not.toBeNull();
    expect(card.querySelector('.pos-card-header h2')).toBe(root.querySelector('h2'));
    const tabs = tabsOf(root);
    const entries = [...root.querySelectorAll<HTMLElement>('.journal > li')];
    expect(entries.length).toBeGreaterThan(1);
    expect(entries.every((li) => li.hasAttribute('data-key'))).toBe(true);
    views$.next({ kind: 'ready', value: { run, requests: [question] } });
    await frame();
    expect(root.querySelector('h2')!.closest('.pos-card')).toBe(card);
    expect(tabsOf(root)).toBe(tabs);
    const after = [...root.querySelectorAll<HTMLElement>('.journal > li')];
    expect(after[0]).toBe(entries[0]);
    expect(after[1]).toBe(entries[1]);
  });
});

describe('<nexus-run-page> cancellation (Cancelling a run from its page)', () => {
  const running: Run = { ...run, status: 'running', finishedAt: null, exitCode: null };

  /** A fake gateway that records the cancelled run ids and answers with `answer`. */
  function cancelling(answer: () => Observable<void> = () => of(undefined)) {
    const calls: string[] = [];
    const gateway: RunControlGateway = { cancel: (runId) => { calls.push(runId); return answer(); } };
    return { calls, gateway };
  }

  async function mountWith(subject: Run, gateway: RunControlGateway, localWrites: string): Promise<ShadowRoot> {
    document.documentElement.dataset['localWrites'] = localWrites;
    setup(() => of(subject));
    configure({ ...services(), runControl: gateway } as Services);
    return mount(subject.id);
  }

  const button = (root: ShadowRoot, label: string) => [...root.querySelectorAll<HTMLButtonElement>('button')].find((b) => b.textContent?.trim() === label) ?? null;
  /** Clicks the button named `label`, and fails on an assertion when the page shows none. */
  const press = (root: ShadowRoot, label: string) => {
    const target = button(root, label);
    expect(target, `the « ${label} » button`).not.toBeNull();
    target!.click();
  };
  const settle = async () => {
    await new Promise((r) => setTimeout(r, 0));
    await frame();
  };
  const confirm = async (root: ShadowRoot) => {
    press(root, 'Annuler le run');
    await frame();
    press(root, "Confirmer l'annulation");
    await settle();
  };

  afterEach(() => {
    delete document.documentElement.dataset['localWrites'];
  });

  it('offers « Annuler le run » as a pos-chip on a running run under data-local-writes="true"', async () => {
    const root = await mountWith(running, cancelling().gateway, 'true');
    const offer = button(root, 'Annuler le run');
    expect(offer, 'the « Annuler le run » button').not.toBeNull();
    expect(offer!.classList).toContain('pos-chip');
  });

  it('asks for a confirmation on a first click, next to the button, and cancels nothing', async () => {
    const { calls, gateway } = cancelling();
    const root = await mountWith(running, gateway, 'true');
    press(root, 'Annuler le run');
    await settle();
    const confirmation = button(root, "Confirmer l'annulation");
    expect(confirmation, 'the « Confirmer l\'annulation » button').not.toBeNull();
    expect(confirmation!.classList).toContain('pos-button');
    expect(button(root, 'Garder le run'), 'the « Garder le run » button').not.toBeNull();
    expect(calls).toEqual([]);
  });

  it('hides the confirmation on « Garder le run » and cancels nothing', async () => {
    const { calls, gateway } = cancelling();
    const root = await mountWith(running, gateway, 'true');
    press(root, 'Annuler le run');
    await frame();
    press(root, 'Garder le run');
    await settle();
    expect(button(root, "Confirmer l'annulation")).toBeNull();
    expect(button(root, 'Garder le run')).toBeNull();
    expect(button(root, 'Annuler le run')).not.toBeNull();
    expect(calls).toEqual([]);
  });

  it('cancels the run through the gateway with its id on confirmation and says the cancellation is requested (Run cancelled)', async () => {
    const { calls, gateway } = cancelling();
    const root = await mountWith(running, gateway, 'true');
    await confirm(root);
    expect(calls).toEqual(['r1']);
    expect(root.textContent).toContain('Annulation demandée');
  });

  it('says the run ended before the cancellation on a 409 and no longer offers « Annuler le run » (Run already ended)', async () => {
    const { gateway } = cancelling(() => throwError(() => new GatewayRejectedError(409, 'run_finished')));
    const root = await mountWith(running, gateway, 'true');
    await confirm(root);
    expect(root.textContent).toContain("Le run s'est terminé avant l'annulation, rien n'a été arrêté.");
    expect(button(root, 'Annuler le run')).toBeNull();
    expect(button(root, "Confirmer l'annulation")).toBeNull();
  });

  it('says the operator no longer lists the run and to reload the page on a 404 (Run unknown to the operator)', async () => {
    const { gateway } = cancelling(() => throwError(() => new GatewayRejectedError(404, 'run_not_found')));
    const root = await mountWith(running, gateway, 'true');
    await confirm(root);
    expect(root.textContent).toContain("L'opérateur ne liste plus ce run, rien n'a été arrêté. Rechargez la page pour voir son dernier état.");
  });

  it('says nothing was stopped and to try again on a 502, and offers « Annuler le run » again (Operator unreachable)', async () => {
    const { gateway } = cancelling(() => throwError(() => new GatewayRejectedError(502, 'operator_unreachable')));
    const root = await mountWith(running, gateway, 'true');
    await confirm(root);
    expect(root.textContent).toContain("L'opérateur n'a pas répondu, rien n'a été arrêté. Réessayez dans un moment.");
    expect(button(root, 'Annuler le run')).not.toBeNull();
  });

  it('offers no « Annuler le run » on a completed run', async () => {
    const root = await mountWith({ ...run, status: 'completed', exitCode: 0 }, cancelling().gateway, 'true');
    expect(root.querySelector('h2')).not.toBeNull();
    expect(button(root, 'Annuler le run')).toBeNull();
  });

  it('offers no « Annuler le run » on a running run under data-local-writes="false"', async () => {
    const root = await mountWith(running, cancelling().gateway, 'false');
    expect(root.querySelector('h2')).not.toBeNull();
    expect(button(root, 'Annuler le run')).toBeNull();
  });
});
