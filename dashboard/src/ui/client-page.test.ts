// @vitest-environment jsdom
import { NEVER, type Observable, of, Subject, throwError } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BacklogGateway } from '../application/backlog';
import { ChangeBoard } from '../application/board';
import { ClientProfile, type OwnerRepositories } from '../application/client';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import { InMemoryKanban } from '../application/in-memory-kanban';
import type { MilestoneList } from '../application/kanban';
import type { RunsGateway } from '../application/ports';
import { RepositoryCatalog } from '../application/repositories';
import { ShowRuns, FollowRun, WatchSource } from '../application/usecases';
import type { BacklogItem } from '../domain/backlog';
import type { ClientPage, ClientSummary } from '../domain/clients';
import type { KanbanBoard, KanbanFilter, KanbanItem, Milestone } from '../domain/kanban';
import type { ForgeRepository } from '../domain/repositories';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureBoard } from './board-services';
import { configureBudget } from './budget-services';
import { configureRepositories } from './repositories-services';
import { configure } from './services';
import './index';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let S: typeof import('./client-services');
const SERVICES = './client-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./client-services');
});

class FakeEventSource implements EventSourceLike {
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(readonly url: string) {}
  addEventListener(): void {}
  close(): void {}
}

const summary = (over: Partial<ClientSummary> = {}): ClientSummary => ({
  name: 'acme', kind: 'organization', favorite: false, repositories: 2, openCards: 3, awaitingYou: 0, failedRuns24h: 0, nextMilestone: null, lastActivity: null, ...over,
});
const repo = (fullName: string): ForgeRepository => {
  const [owner = '', name = ''] = fullName.split('/');
  return { fullName, owner, name, private: false, archived: false, mirror: false, empty: false, project: null };
};
const milestone = (id: number, title: string, over: Partial<Milestone> = {}): Milestone => ({ id, title, dueOn: null, state: 'open', late: false, ...over });
const item = (id: string, over: Partial<KanbanItem> = {}): KanbanItem => ({
  id, type: 'Task', title: id, description: '', priority: 'P2', project: 'acme/api', change: null, status: 'backlog', blocked: false, runs: [],
  progress: null, repository: 'acme/api', client: 'acme', milestone: null, buildBranch: null, ...over,
});
const boardOf = (done: number, other: number): KanbanBoard => ({ clients: [], columns: [{ id: 'idea', total: other, cards: [] }, { id: 'done', total: done, cards: [] }] });

class Fakes {
  clients: ClientPage | Error = { clients: [summary()], total: 1, page: 1, limit: 100 };
  owned: OwnerRepositories = { repositories: [repo('acme/api'), repo('acme/web')], state: 'fresh' };
  lists = new Map<string, MilestoneList | Error>([
    ['acme/api', { milestones: [milestone(1, 'Lancement', { dueOn: new Date('2026-12-02T00:00:00Z'), late: true })], state: 'fresh' }],
    ['acme/web', { milestones: [milestone(2, 'Lancement'), milestone(3, 'v2', { dueOn: new Date('2027-01-15T00:00:00Z') })], state: 'fresh' }],
  ]);
  progress = new Map<number, KanbanBoard>([[1, boardOf(1, 2)], [2, boardOf(1, 0)], [3, boardOf(0, 0)]]);
  items: KanbanItem[] = [item('Audit'), item('Badge', { repository: 'acme/web', project: 'acme/web' })];
  pendingClients: Subject<ClientPage> | null = null;
}

let fakes: Fakes;
let root: ShadowRoot;
const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  for (let i = 0; i < 3; i++) {
    await frame();
    await new Promise((r) => setTimeout(r, 0));
  }
};

async function mount(search: string, setup: (f: Fakes) => void = () => undefined): Promise<void> {
  window.history.replaceState(null, '', `/client${search}`);
  document.documentElement.dataset['localWrites'] = 'true';
  fakes = new Fakes();
  setup(fakes);
  const f = fakes;
  const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const feed = new MercureFeed(connection);
  const requests = { listAll: () => of([]) };
  const clock = { now: () => new Date('2026-12-01T10:00:00Z') };
  configure({ showRuns: new ShowRuns(runs, feed, requests), followRun: new FollowRun(runs, feed, requests), watchSource: new WatchSource(runs, feed), clock, realtime: connection });
  const backlog = { list: (): Observable<readonly BacklogItem[]> => of(f.items) } as unknown as BacklogGateway;
  const kanban = new InMemoryKanban(backlog.list, () => null);
  configureBoard(new ChangeBoard(backlog, kanban, { estimate: () => NEVER }, clock), { changes: () => NEVER }, { visible$: of(false) }, { load: () => [], save: () => true });
  configureBudget({ list: () => of([]), get: () => NEVER, setCaps: () => NEVER });
  configureRepositories(new RepositoryCatalog({ all: () => of(f.owned.repositories) }));
  S.configureClient(
    new ClientProfile(
      { list: () => (f.pendingClients ?? (f.clients instanceof Error ? throwError(() => f.clients) : of(f.clients))) as Observable<ClientPage> },
      { ofOwner: () => of(f.owned) },
      {
        milestones: (r: string) => {
          const l = f.lists.get(r);
          return l === undefined ? NEVER : l instanceof Error ? throwError(() => l) : of(l);
        },
        board: (filter: KanbanFilter) => of(f.progress.get(filter.milestone as number) ?? boardOf(0, 0)),
      },
    ),
  );
  document.body.innerHTML = '<nexus-client-page></nexus-client-page>';
  root = document.body.firstElementChild!.shadowRoot!;
  await settle();
}

afterEach(() => {
  document.body.innerHTML = '';
  delete document.documentElement.dataset['localWrites'];
  delete document.documentElement.dataset['forgeUrl'];
  window.history.replaceState(null, '', '/');
});

const text = (node: Node | null | undefined): string => (node?.textContent ?? '').replace(/\s+/g, ' ').trim();
const board = (): ShadowRoot | null => root.querySelector('nexus-board-page')?.shadowRoot ?? null;
const milestoneCards = (): HTMLElement[] => [...root.querySelectorAll<HTMLElement>('.milestone-card')];

describe('<nexus-client-page>', () => {
  it('says the page is loading while the client is read', async () => {
    await mount('?owner=acme', (f) => (f.pendingClients = new Subject()));
    expect(text(root.querySelector('[role="status"]'))).toBe('Chargement du client acme…');
  });

  it('titles the page with the client in mono, says its kind, its repositories and its open cards, and offers « Nouvelle idée »', async () => {
    await mount('?owner=acme');
    const title = root.querySelector('h2.client-name');
    expect(text(title)).toBe('acme');
    expect(text(root.querySelector('.subtitle'))).toBe('Organisation · 2 dépôts · 3 cartes ouvertes');
    const idea = [...root.querySelectorAll<HTMLAnchorElement>('a')].find((a) => text(a) === 'Nouvelle idée');
    expect(idea?.getAttribute('href')).toBe('backlog');
    expect(idea?.classList.contains('primary')).toBe(true);
  });

  it('offers « Ouvrir dans Forgejo » on the page of the client on the forge, in a new tab, and nothing without its address', async () => {
    document.documentElement.dataset['forgeUrl'] = 'https://forgejo.example/';
    await mount('?owner=acme');
    const forge = [...root.querySelectorAll<HTMLAnchorElement>('a')].find((a) => text(a) === 'Ouvrir dans Forgejo');
    expect(forge?.getAttribute('href')).toBe('https://forgejo.example/acme');
    expect(forge?.getAttribute('target')).toBe('_blank');
    expect(forge?.getAttribute('rel')).toBe('noopener');

    delete document.documentElement.dataset['forgeUrl'];
    await mount('?owner=acme');
    expect([...root.querySelectorAll('a')].some((a) => text(a) === 'Ouvrir dans Forgejo')).toBe(false);
  });

  it('shows a card per open milestone with its due date, its lateness, its progress, its repositories and its source', async () => {
    await mount('?owner=acme');
    const [launch, v2] = milestoneCards();
    expect(milestoneCards()).toHaveLength(2);
    expect(text(launch!.querySelector('h3'))).toBe('Lancement');
    const due = launch!.querySelector('.due');
    expect(text(due)).toBe('✕ 2 déc., en retard');
    expect(due!.classList.contains('late')).toBe(true);
    const bar = launch!.querySelector('[role="img"]');
    expect(bar?.getAttribute('aria-label')).toBe('2 cartes sur 4 terminées');
    expect(text(launch!.querySelector('.repositories'))).toBe('api, web');
    expect(text(launch!.querySelector('.source'))).toBe('milestone Forgejo');
    expect(text(v2!.querySelector('.due'))).toBe('Échéance 15 janv.');
    expect(v2!.querySelector('[role="img"]')).toBeNull();
    expect(text(v2!.querySelector('.progress'))).toBe('Aucune carte');
  });

  it('hides the milestones when the client has none open', async () => {
    await mount('?owner=acme', (f) => f.lists.clear());
    expect(root.querySelector('.milestones')?.closest('[hidden]')).not.toBeNull();
  });

  it('names the repositories whose milestones could not be read', async () => {
    await mount('?owner=acme', (f) => f.lists.set('acme/web', new GatewayUnreachableError()));
    expect(text(root.querySelector('.notice'))).toBe("Les milestones de acme/web n'ont pas pu être lues : elles ne figurent pas sur cette page. Rechargez la page pour les lire à nouveau.");
  });

  it('shows the kanban of the client, in lanes by repository, without client filter', async () => {
    await mount('?owner=acme');
    const kanban = board();
    expect(kanban).not.toBeNull();
    expect(root.querySelector('nexus-board-page')!.getAttribute('client')).toBe('acme');
    expect([...kanban!.querySelectorAll('section.lane')].map((l) => text(l.querySelector('h3')))).toEqual(['api 1', 'web 1']);
  });

  it('says the client has no card and how to create one, instead of an empty kanban', async () => {
    await mount('?owner=acme', (f) => (f.clients = { clients: [summary({ openCards: 0 })], total: 1, page: 1, limit: 100 }));
    expect(board()).toBeNull();
    const empty = root.querySelector('.empty');
    expect(text(empty)).toContain('Aucune carte pour ce client.');
    expect(text(empty)).toContain('Créez une idée');
  });

  it('says that no client has this name and leads back to the clients', async () => {
    await mount('?owner=nobody', (f) => {
      f.clients = { clients: [], total: 0, page: 1, limit: 100 };
      f.owned = { repositories: [], state: 'fresh' };
    });
    const problem = root.querySelector('[role="alert"]');
    expect(text(problem)).toContain("Aucun client ne s'appelle « nobody ».");
    expect([...problem!.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toContain('clients');
    expect(board()).toBeNull();
  });

  it('says the address names no client', async () => {
    await mount('');
    expect(text(root.querySelector('[role="alert"]'))).toContain("L'adresse n'indique aucun client.");
  });

  it('says the list of the forge was not read yet, and reads again on « Réessayer »', async () => {
    await mount('?owner=acme', (f) => {
      f.clients = { clients: [], total: 0, page: 1, limit: 100 };
      f.owned = { repositories: [], state: 'unavailable' };
    });
    expect(text(root.querySelector('[role="alert"]'))).toContain("La liste des dépôts de la forge n'a pas encore été lue.");
    fakes.clients = { clients: [summary()], total: 1, page: 1, limit: 100 };
    fakes.owned = { repositories: [repo('acme/api')], state: 'fresh' };
    [...root.querySelectorAll('button')].find((b) => text(b) === 'Réessayer')!.click();
    await settle();
    expect(text(root.querySelector('h2.client-name'))).toBe('acme');
  });

  it('says what happened and what to do when the server does not answer or fails', async () => {
    await mount('?owner=acme', (f) => (f.clients = new GatewayUnreachableError()));
    expect(text(root.querySelector('[role="alert"]'))).toContain('Le serveur du dashboard ne répond pas.');
    await mount('?owner=acme', (f) => (f.clients = new GatewayRejectedError(500, null)));
    expect(text(root.querySelector('[role="alert"]'))).toContain('consultez les journaux du serveur');
  });
});
