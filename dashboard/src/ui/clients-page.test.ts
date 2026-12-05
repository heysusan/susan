// @vitest-environment jsdom
import { NEVER, type Observable, of, Subject, throwError } from 'rxjs';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ClientDirectory, type ClientsGateway } from '../application/clients';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { ClientPage, ClientQuery, ClientSummary } from '../domain/clients';
import './index';

// Loaded per test, so that a missing module fails each test instead of the whole file.
let S: typeof import('./clients-services');
const SERVICES = './clients-services';
beforeEach(async () => {
  S = (await import(/* @vite-ignore */ SERVICES)) as typeof import('./clients-services');
});

const NOW = new Date('2026-11-30T12:00:00Z');
const HOUR = 3_600_000;

const client = (name: string, over: Partial<ClientSummary> = {}): ClientSummary => ({
  name, kind: 'organization', favorite: false, repositories: 3, openCards: 4, awaitingYou: 2, failedRuns24h: 0,
  nextMilestone: null, lastActivity: new Date(NOW.getTime() - 3 * HOUR), ...over,
});

const ACME = client('acme', {
  favorite: true, failedRuns24h: 2,
  nextMilestone: { repository: 'acme/site', id: 1, title: 'Lancement', dueOn: new Date('2026-11-20T00:00:00Z'), late: true },
});
const ZED = client('zed', { kind: 'user', repositories: 1, openCards: 0, awaitingYou: 0, lastActivity: null });

class FakeGateway implements ClientsGateway {
  readonly queries: ClientQuery[] = [];
  readonly marks: string[] = [];
  listed: readonly ClientSummary[] = [ACME, ZED];
  total = 2;
  pageResult: ((q: ClientQuery) => Observable<ClientPage>) | null = null;
  overviewResult: Observable<ClientPage> | null = null;
  markResult: Observable<void> = of(undefined);
  list = (q: ClientQuery): Observable<ClientPage> => {
    if (q.limit !== undefined) {
      return this.overviewResult ?? of({ clients: [ACME, ZED, client('beta', { repositories: 6, awaitingYou: 3 })], total: 3, page: 1, limit: 100 });
    }
    this.queries.push(q);
    return this.pageResult?.(q) ?? of({ clients: this.listed, total: this.total, page: q.page, limit: 10 });
  };
  favorite = (owner: string): Observable<void> => {
    this.marks.push(`PUT ${owner}`);
    return this.markResult;
  };
  unfavorite = (owner: string): Observable<void> => {
    this.marks.push(`DELETE ${owner}`);
    return this.markResult;
  };
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};

let gateway: FakeGateway;
let root: ShadowRoot;

async function mount(search = '', setup: (g: FakeGateway) => void = () => undefined): Promise<void> {
  history.replaceState(null, '', `/clients${search}`);
  gateway = new FakeGateway();
  setup(gateway);
  S.configureClients(new ClientDirectory(gateway, { now: () => NOW }), { now: () => NOW });
  document.body.innerHTML = '<nexus-clients-page></nexus-clients-page>';
  root = document.body.firstElementChild!.shadowRoot!;
  await settle();
}

afterEach(() => {
  vi.useRealTimers();
  document.body.innerHTML = '';
});

const norm = (s: string | null | undefined): string => (s ?? '').replace(/[  \s]+/g, ' ').trim();
const text = (): string => norm(root.textContent);
/** The text nodes of `el`, joined by a space, as a reader hears the blocks one after the other. */
const spaced = (el: Element | null | undefined): string => {
  if (el === null || el === undefined) return '';
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  const parts: string[] = [];
  for (let n = walker.nextNode(); n !== null; n = walker.nextNode()) parts.push(n.textContent ?? '');
  return norm(parts.join(' '));
};
const rows = (): HTMLTableRowElement[] => [...root.querySelectorAll<HTMLTableRowElement>('tbody tr')];
const cells = (row: Element): string[] => [...row.querySelectorAll('th, td')].map(spaced);
const chip = (label: string): HTMLButtonElement => [...root.querySelectorAll<HTMLButtonElement>('.pos-chip')].find((b) => norm(b.textContent) === label)!;
const button = (label: string): HTMLButtonElement => [...root.querySelectorAll<HTMLButtonElement>('button')].find((b) => norm(b.textContent) === label)!;
const star = (name: string): HTMLButtonElement => root.querySelector<HTMLButtonElement>(`button.star[data-client="${name}"]`)!;
const stat = (label: string): string => spaced([...root.querySelectorAll('.pos-stat')].find((s) => norm(s.textContent).includes(label)));

describe('<nexus-clients-page>', () => {
  it('reads the active clients of page 1 by default, and gives the totals of every client in its heading', async () => {
    await mount();
    expect(gateway.queries).toEqual([{ q: '', show: 'active', page: 1 }]);
    expect(norm(root.querySelector('h2.summary')?.textContent)).toBe('3 clients, 10 dépôts');
  });

  it('shows the four figures, and the failed runs in the alert tone with the number of clients', async () => {
    await mount();
    expect(stat('Clients actifs, 30 jours')).toMatch(/^2 Clients actifs, 30 jours/);
    expect(stat('Cartes à traiter')).toMatch(/^5 Cartes à traiter/);
    expect(stat('Runs en échec, 24 h')).toBe('2 Runs en échec, 24 h ✕ chez 1 client');
    expect(stat('Milestones en retard')).toMatch(/^1 Milestones en retard/);
    const failed = [...root.querySelectorAll('.pos-stat')].find((s) => norm(s.textContent).includes('Runs en échec'))!;
    expect(failed.querySelector('.pos-icon')?.getAttribute('data-tone')).toBe('alert');
  });

  it('shows a row per client, with a header for each column', async () => {
    await mount();
    expect([...root.querySelectorAll('thead th')].map((th) => [norm(th.textContent), th.getAttribute('scope')])).toEqual([
      ['Favori', 'col'], ['Client', 'col'], ['Dépôts', 'col'], ['À traiter', 'col'], ['Cartes ouvertes', 'col'],
      ['Dernier run', 'col'], ['Prochaine milestone', 'col'], ['Activité', 'col'],
    ]);
    const [acme, zed] = rows().map(cells);
    expect(acme).toEqual(['', 'acme Organisation', '3', '2', '4', '✕ 2 en échec, 24 h', 'Lancement · 20 nov. · en retard', 'il y a 3 heures']);
    expect(zed).toEqual(['', 'zed Compte personnel', '1', '0', '0', 'Aucun échec, 24 h', 'Aucune', 'Aucune']);
  });

  it('links each client to its page, and marks the cards to handle when there are some', async () => {
    await mount();
    expect(rows()[0]!.querySelector('a')?.getAttribute('href')).toBe('client?owner=acme');
    expect(rows()[0]!.querySelector('.awaiting')?.classList.contains('some')).toBe(true);
    expect(rows()[1]!.querySelector('.awaiting')?.classList.contains('some')).toBe(false);
    expect(rows()[0]!.querySelector('.milestone')?.classList.contains('late')).toBe(true);
  });

  it('names the favorite button after the client and its state', async () => {
    await mount();
    expect(star('acme').getAttribute('aria-pressed')).toBe('true');
    expect(star('acme').getAttribute('aria-label')).toBe('Retirer acme des favoris');
    expect(star('zed').getAttribute('aria-pressed')).toBe('false');
    expect(star('zed').getAttribute('aria-label')).toBe('Ajouter zed aux favoris');
  });

  it('marks a favorite at once with PUT, and keeps the focus on the button', async () => {
    await mount();
    star('zed').focus();
    star('zed').click();
    await settle();
    expect(gateway.marks).toEqual(['PUT zed']);
    expect(star('zed').getAttribute('aria-pressed')).toBe('true');
    expect(root.activeElement).toBe(star('zed'));
  });

  it('removes a favorite with DELETE, and puts it back with a message when the server fails', async () => {
    const pending = new Subject<void>();
    await mount('', (g) => (g.markResult = pending));
    star('acme').click();
    await settle();
    expect(gateway.marks).toEqual(['DELETE acme']);
    expect(star('acme').getAttribute('aria-pressed')).toBe('false');
    pending.error(new GatewayUnreachableError());
    await settle();
    expect(star('acme').getAttribute('aria-pressed')).toBe('true');
    expect(norm(root.querySelector('[role=alert]')?.textContent)).toBe(
      "acme n'a pas pu être retiré des favoris : le serveur du dashboard ne répond pas. Le client reste en favori. Réessayez dans un instant.",
    );
  });

  it('reads the filter, the search and the page from the address', async () => {
    await mount('?show=failed&q=ac&page=2', (g) => (g.total = 25));
    expect(gateway.queries).toEqual([{ q: 'ac', show: 'failed', page: 2 }]);
    expect(chip('✕ Run en échec').getAttribute('aria-pressed')).toBe('true');
    expect(root.querySelector<HTMLInputElement>('input[type=search]')!.value).toBe('ac');
  });

  it('falls back on the active clients for an unknown filter', async () => {
    await mount('?show=nope&page=x');
    expect(gateway.queries).toEqual([{ q: '', show: 'active', page: 1 }]);
  });

  it('reads the clients of a filter on a click, from page 1, and writes it in the address', async () => {
    await mount('?page=2', (g) => (g.total = 25));
    chip('Favoris').click();
    await settle();
    expect(gateway.queries.at(-1)).toEqual({ q: '', show: 'favorites', page: 1 });
    expect(location.search).toBe('?show=favorites');
    expect(chip('Favoris').getAttribute('aria-pressed')).toBe('true');
    expect(chip('Actifs, 30 jours').getAttribute('aria-pressed')).toBe('false');
    chip('Tous').click();
    await settle();
    expect(gateway.queries.at(-1)).toEqual({ q: '', show: 'all', page: 1 });
  });

  it('searches once the typing stops for 300 ms, and writes the search in the address', async () => {
    await mount();
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const input = root.querySelector<HTMLInputElement>('input[type=search]')!;
    for (const value of ['a', 'ac', 'acm']) {
      input.value = value;
      input.dispatchEvent(new Event('input'));
      vi.advanceTimersByTime(100);
    }
    expect(gateway.queries).toHaveLength(1);
    vi.advanceTimersByTime(300);
    vi.useRealTimers();
    await settle();
    expect(gateway.queries.at(-1)).toEqual({ q: 'acm', show: 'active', page: 1 });
    expect(location.search).toBe('?show=active&q=acm');
  });

  it('pages through the clients and says which ones are shown', async () => {
    await mount('', (g) => (g.total = 25));
    expect(text()).toContain('Clients 1 à 10 sur 25');
    expect(button('Précédents').disabled).toBe(true);
    button('Suivants').click();
    await settle();
    expect(gateway.queries.at(-1)).toEqual({ q: '', show: 'active', page: 2 });
    expect(location.search).toBe('?show=active&page=2');
    expect(text()).toContain('Clients 11 à 20 sur 25');
    button('Suivants').click();
    await settle();
    expect(text()).toContain('Clients 21 à 25 sur 25');
    expect(button('Suivants').disabled).toBe(true);
  });

  it('says it is loading while the clients are read', async () => {
    await mount('', (g) => (g.pageResult = () => NEVER));
    const status = root.querySelector('[aria-busy="true"]');
    expect(norm(status?.textContent)).toContain('Chargement des clients…');
  });

  it('says that no client waits on an open card, and how to see the others', async () => {
    await mount('', (g) => {
      g.listed = [];
      g.total = 0;
    });
    expect(root.querySelector('table')).toBeNull();
    expect(text()).toContain("Aucun client n'a de carte ouverte");
    expect(text()).toContain('Choisissez « Tous » pour voir chaque client de la forge.');
  });

  it('says that nothing matches the search, and clears it on request', async () => {
    await mount('?q=zzz', (g) => {
      g.listed = [];
      g.total = 0;
    });
    expect(text()).toContain('Aucun client ne correspond à « zzz »');
    button('Effacer la recherche').click();
    await settle();
    expect(gateway.queries.at(-1)).toEqual({ q: '', show: 'active', page: 1 });
    expect(root.querySelector<HTMLInputElement>('input[type=search]')!.value).toBe('');
  });

  it('says that the clients could not be read and offers to try again', async () => {
    let fail = true;
    await mount('', (g) => (g.pageResult = (q) => (fail ? throwError(() => new GatewayRejectedError(500, null)) : of({ clients: [ZED], total: 1, page: q.page, limit: 10 }))));
    expect(spaced(root.querySelector('.list [role=alert]'))).toBe(
      "La liste des clients n'a pas pu être chargée. Le serveur du dashboard a rencontré un problème en la lisant. Réessayez dans un instant ; si cela continue, consultez les journaux du serveur. Réessayer",
    );
    fail = false;
    button('Réessayer').click();
    await settle();
    expect(rows()).toHaveLength(1);
  });

  it('keeps the table when the figures cannot be computed, and says so', async () => {
    await mount('', (g) => (g.overviewResult = throwError(() => new GatewayUnreachableError())));
    expect(rows()).toHaveLength(2);
    expect(norm(root.querySelector('.stats-problem')?.textContent)).toContain(
      "Les chiffres des clients n'ont pas pu être calculés : le serveur du dashboard ne répond pas.",
    );
    expect(norm(root.querySelector('h2.summary')?.textContent)).toBe('Clients');
  });
});
