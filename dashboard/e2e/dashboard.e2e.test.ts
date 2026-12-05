// @vitest-environment node
// Scénario de bout en bout contre un vrai Caddy : voir scripts/e2e.sh (variables E2E_URL, E2E_STATES_DIR et MERCURE_PUBLISHER_JWT_KEY).
import { mkdirSync, renameSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { FollowRun, ShowRuns, WatchSource } from '../src/application/usecases';
import { systemClock } from '../src/infrastructure/system-clock';
import { HttpRunsGateway } from '../src/infrastructure/http-gateway';
import { HttpRequestsGateway } from '../src/infrastructure/http-requests-gateway';
import { MercureConnection } from '../src/infrastructure/mercure-connection';
import { MercureFeed } from '../src/infrastructure/mercure-feed';
import { MercureRequestsFeed } from '../src/infrastructure/mercure-requests-feed';
import type { RunEvent } from '../src/domain/run';
import { publish } from './hub';
import { JSDOM } from 'jsdom';

// jsdom remplace Event, ce que l'EventSource de Node refuse : on n'expose que le DOM utile.
const { window } = new JSDOM('<!doctype html><body></body>', { pretendToBeVisual: true });
for (const name of ['window', 'document', 'HTMLElement', 'customElements', 'CustomEvent', 'requestAnimationFrame', 'cancelAnimationFrame', 'CSS', 'CSSStyleSheet'] as const) {
  Object.defineProperty(globalThis, name, { value: name === 'window' ? window : (window as any)[name], configurable: true });
}
const { configure } = await import('../src/ui/services');
await import('../src/ui/index');

const base = process.env['E2E_URL'];
const dir = process.env['E2E_STATES_DIR'];
const secret = process.env['MERCURE_PUBLISHER_JWT_KEY'];

function state(id: string, status: string, steps: Record<string, string>): void {
  const States = Object.fromEntries(Object.entries(steps).map(([n, s]) => [n, { Name: n, Status: s, StartedAt: '2026-10-13T09:00:00Z', CompletedAt: s === 'completed' ? '2026-10-13T09:00:04Z' : '0001-01-01T00:00:00Z' }]));
  const doc = { WorkflowID: id, WorkflowName: 'deploy', Status: status, CurrentStep: '', States, StartedAt: '2026-10-13T09:00:00Z', UpdatedAt: new Date().toISOString(), CompletedAt: status === 'running' ? '0001-01-01T00:00:00Z' : '2026-10-13T09:00:10Z' };
  writeFileSync(join(dir!, `${id}.json.tmp`), JSON.stringify(doc));
  renameSync(join(dir!, `${id}.json.tmp`), join(dir!, `${id}.json`));
}

async function until(check: () => boolean, what: string): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (check()) return;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`timeout: ${what}`);
}

describe.skipIf(base === undefined)('dashboard end to end', () => {
  it('shows a workflow starting, progressing and failing a step, then finishing', async () => {
    mkdirSync(dir!, { recursive: true });
    const gateway = new HttpRunsGateway(`${base}/api`, (url, init) => fetch(url, init));
    const connection = new MercureConnection(`${base}/.well-known/mercure`, (u) => new (globalThis as any).EventSource(u));
    const feed = new MercureFeed(connection);
    const requests = new HttpRequestsGateway(`${base}/api`, (url, init) => fetch(url, init));
    configure({ showRuns: new ShowRuns(gateway, feed, requests), followRun: new FollowRun(gateway, feed, requests), watchSource: new WatchSource(gateway, feed), clock: systemClock, realtime: connection });

    document.body.innerHTML = '<nexus-source-status></nexus-source-status><nexus-run-list></nexus-run-list><nexus-run-summary></nexus-run-summary>';
    const text = (sel: string) => document.querySelector(sel)!.shadowRoot!.textContent ?? '';

    await until(() => text('nexus-source-status').includes('connecté') && text('nexus-run-list').includes('Aucun run'), 'empty list and connected feed');

    state('e2e-1', 'running', { build: 'running' });
    await until(() => text('nexus-run-list').includes('▶ En cours'), 'run appears as running');

    await until(() => text('nexus-run-summary').includes('Aucun run choisi'), 'empty summary before a choice');
    document.querySelector('nexus-run-summary')!.setAttribute('run-id', 'e2e-1');
    await until(() => text('nexus-run-summary').includes('0 / 1 étapes'), 'summary loads the selected run');

    state('e2e-1', 'running', { build: 'completed', test: 'failed' });
    await until(() => text('nexus-run-summary').includes('2 / 2 étapes') && text('nexus-run-summary').includes('1 en échec'), 'failed step counted in the summary');

    state('e2e-1', 'completed', { build: 'completed', test: 'failed' });
    await until(() => text('nexus-run-list').includes('✓ Terminé'), 'run finished');

    document.body.innerHTML = '';
  }, 30_000);
});

describe.skipIf(base === undefined || secret === undefined)('one realtime connection against the real hub', () => {
  it('opens one EventSource on /runs and /requests and routes each message to the adapter of its topic, without warning', async () => {
    mkdirSync(dir!, { recursive: true });
    const urls: string[] = [];
    const warnings: unknown[] = [];
    const warn = (_: string, cause: unknown): void => { warnings.push(cause); };
    const connection = new MercureConnection(`${base}/.well-known/mercure`, (u) => {
      urls.push(u);
      return new (globalThis as any).EventSource(u);
    }, undefined, warn);
    const states: string[] = [];
    const runs: RunEvent[] = [];
    let requests = 0;
    const watching = connection.connection().subscribe((s) => states.push(s));
    const subscriptions = [
      new MercureFeed(connection, warn).all().subscribe((e) => runs.push(e)),
      new MercureRequestsFeed(connection, warn).changes().subscribe(() => { requests++; }),
    ];

    await until(() => states.includes('connected'), 'the hub accepts the subscription to two topics');
    expect(urls).toHaveLength(1);
    expect(urls[0]).toContain('?match=%2Fruns&match=%2Frequests');

    await publish(base!, secret!, '/requests', { type: 'request.opened', requestId: 'e2e-2/q1', itemId: 'item-1', runId: 'e2e-2', kind: 'decision', question: 'Quelle base utiliser ?', deadline: '2026-11-02T10:00:00Z', at: '2026-11-02T09:00:00Z' });
    await until(() => requests === 1, 'the request message reaches the requests adapter');

    state('e2e-2', 'completed', { build: 'completed' });
    await until(() => runs.some((e) => e.runId === 'e2e-2'), 'the run message reaches the runs adapter');

    expect(requests).toBe(1);
    expect(runs.every((e) => e.runId === 'e2e-2')).toBe(true);
    expect(warnings).toEqual([]);
    expect(urls).toHaveLength(1);

    subscriptions.forEach((s) => s.unsubscribe());
    expect(states.at(-1)).toBe('idle');
    watching.unsubscribe();
  }, 30_000);
});
