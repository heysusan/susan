// @vitest-environment node
// Scénario de bout en bout contre un vrai Caddy : la page « À traiter par vous » se met à jour quand le hub Mercure annonce une
// demande. Voir scripts/e2e.sh (variables E2E_URL et MERCURE_PUBLISHER_JWT_KEY).
import { JSDOM } from 'jsdom';
import { of, type Observable } from 'rxjs';
import { RequestsBoard, type RequestsGateway } from '../src/application/requests';
import { FollowRun, ShowRuns, WatchSource } from '../src/application/usecases';
import type { AgentRequest } from '../src/domain/agent-request';
import { HttpRunsGateway } from '../src/infrastructure/http-gateway';
import { HttpRequestsGateway } from '../src/infrastructure/http-requests-gateway';
import { MercureConnection } from '../src/infrastructure/mercure-connection';
import { MercureFeed } from '../src/infrastructure/mercure-feed';
import { MercureRequestsFeed } from '../src/infrastructure/mercure-requests-feed';
import { systemClock } from '../src/infrastructure/system-clock';
import { publish } from './hub';

// jsdom remplace Event, ce que l'EventSource de Node refuse : on n'expose que le DOM utile.
const { window } = new JSDOM('<!doctype html><body></body>', { pretendToBeVisual: true });
for (const name of ['window', 'document', 'HTMLElement', 'customElements', 'CustomEvent', 'requestAnimationFrame', 'cancelAnimationFrame', 'CSS', 'CSSStyleSheet', 'MutationObserver', 'location'] as const) {
  Object.defineProperty(globalThis, name, { value: name === 'window' ? window : (window as any)[name], configurable: true });
}
(window.Element.prototype as any).scrollIntoView = () => undefined;
// jsdom n'a pas matchMedia, que le shell lit (thème, tiroir, mouvement réduit).
(window as any).matchMedia = (media: string) => ({ media, matches: false, addEventListener: () => undefined, removeEventListener: () => undefined });
const { configure } = await import('../src/ui/services');
const { configureRequests } = await import('../src/ui/requests-services');
await import('../src/ui/index');

const base = process.env['E2E_URL'];
const secret = process.env['MERCURE_PUBLISHER_JWT_KEY'];

const request = (id: string, question: string): AgentRequest => ({
  id, itemId: 'item-1', runId: 'run-1', kind: 'decision', question, options: ['A', 'B'], recommended: 'A', resumeStep: 'check', sequence: 1,
  state: 'open', response: null, deadline: new Date(Date.now() + 3_600_000), overdue: false,
});

async function until(check: () => boolean, what: string): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (check()) return;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`timeout: ${what}`);
}

describe.skipIf(base === undefined || secret === undefined)('requests page end to end', () => {
  it('shows a request the moment the hub announces it, and drops it when it is answered elsewhere', async () => {
    let open: AgentRequest[] = [];
    const gateway: RequestsGateway = {
      listOpen: (): Observable<readonly AgentRequest[]> => of([...open]),
      answer: () => of(request('x', 'x')),
      resume: () => of(undefined),
    };
    const connection = new MercureConnection(`${base}/.well-known/mercure`, (u) => new (globalThis as any).EventSource(u));
    const feed = new MercureRequestsFeed(connection);
    // Le shell suit le flux des demandes pour toute la page et lit la carte des sources : il partage la même connexion.
    const runs = new HttpRunsGateway(`${base}/api`, (url, init) => fetch(url, init));
    const runsFeed = new MercureFeed(connection);
    const requests = new HttpRequestsGateway(`${base}/api`, (url, init) => fetch(url, init));
    configure({ showRuns: new ShowRuns(runs, runsFeed, requests), followRun: new FollowRun(runs, runsFeed, requests), watchSource: new WatchSource(runs, runsFeed), clock: systemClock, realtime: connection });
    configureRequests(new RequestsBoard(gateway), feed);

    document.body.innerHTML = '<nexus-shell current="requests"><main><nexus-requests-page></nexus-requests-page></main></nexus-shell>';
    const text = (): string => document.querySelector('nexus-requests-page')!.shadowRoot!.textContent ?? '';
    await until(() => text().includes('Rien à traiter'), 'empty list');
    await new Promise((r) => setTimeout(r, 500)); // l'abonnement au hub est en place avant la première publication

    open = [request('run-1/q1', 'Quelle base utiliser ?')];
    await publish(base!, secret!, '/requests', { type: 'request.opened', requestId: 'run-1/q1', itemId: 'item-1', runId: 'run-1', kind: 'decision', question: 'Quelle base utiliser ?', deadline: '2026-11-02T10:00:00Z', at: '2026-11-02T09:00:00Z' });
    await until(() => text().includes('Quelle base utiliser ?'), 'the request appears without any click');

    open = [];
    await publish(base!, secret!, '/requests', { type: 'request.answered', requestId: 'run-1/q1', itemId: 'item-1', runId: 'run-1', at: '2026-11-02T09:05:00Z' });
    await until(() => text().includes('Rien à traiter'), 'the request leaves the list');

    document.body.innerHTML = '';
  }, 30_000);
});
