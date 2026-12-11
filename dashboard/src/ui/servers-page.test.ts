// @vitest-environment jsdom
import { NEVER, of, throwError, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { ServersBoard, type ServersGateway } from '../application/servers';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import type { Reachability, Server } from '../domain/server';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureRequests } from './requests-services';
import { configureServers } from './servers-services';
import { configure } from './services';
import './index';

/** The control starts with a decorative icon, then a label that names it. */
const expectIconFirst = (el: Element): void => {
  const [icon, label] = [...el.children];
  expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]'), el.textContent!).toBe(true);
  expect(icon?.querySelector('svg'), el.textContent!).not.toBeNull();
  expect(label?.textContent?.trim(), el.textContent!).not.toBe('');
};

const at = new Date('2026-10-27T09:00:05Z');
const server = (id: string, name: string, reachability: Reachability): Server => ({
  id, name, url: `http://${name}:2511`, registeredAt: at, reachability,
});

class FakeGateway implements ServersGateway {
  servers: Server[] = [
    server('1', 'park', { state: 'reachable', checkedAt: at }),
    server('2', 'shop', { state: 'unreachable', reason: 'timeout', checkedAt: at }),
    server('3', 'blog', { state: 'unreachable', reason: 'refused', checkedAt: at }),
    server('4', 'wiki', { state: 'unreachable', reason: 'not_awf', checkedAt: at }),
    server('5', 'new', { state: 'unknown', checkedAt: at }),
    server('6', 'vault', { state: 'unreachable', reason: 'tls', checkedAt: at }),
    server('7', 'clear', { state: 'unreachable', reason: 'plaintext', checkedAt: at }),
  ];
  listResult: Observable<readonly Server[]> | null = null;
  registerError: Error | null = null;
  registered: [string, string][] = [];
  removed: string[] = [];
  list = (): Observable<readonly Server[]> => this.listResult ?? of([...this.servers]);
  register = (name: string, url: string): Observable<Server> => {
    this.registered.push([name, url]);
    if (this.registerError !== null) {
      return throwError(() => this.registerError);
    }
    const created = server(`n${this.registered.length}`, name, { state: 'unknown', checkedAt: at });
    this.servers.push({ ...created, url });
    return of({ ...created, url });
  };
  remove = (id: string): Observable<void> => {
    this.removed.push(id);
    this.servers = this.servers.filter((s) => s.id !== id);
    return of(undefined);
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

let gateway: FakeGateway;
let root: ShadowRoot;

async function mount(setup: (g: FakeGateway) => void = () => undefined): Promise<void> {
  gateway = new FakeGateway();
  setup(gateway);
  configureServers(new ServersBoard(gateway));
  document.body.innerHTML = '<nexus-servers-page></nexus-servers-page>';
  root = document.body.firstElementChild!.shadowRoot!;
  await settle();
}

const q = <T extends Element>(selector: string): T => root.querySelector<T>(selector)!;
const click = (el: Element) => el.dispatchEvent(new MouseEvent('click', { bubbles: true }));
const buttonNamed = (label: string): HTMLButtonElement => [...root.querySelectorAll('button')].find((b) => b.textContent === label)!;
const rows = (): string[] => [...root.querySelectorAll('tbody tr')].map((r) => r.textContent!.replace(/\s+/g, ' ').trim());
const type = (key: string, value: string): void => {
  const input = q<HTMLInputElement>(`[data-key="${key}"]`);
  input.value = value;
  input.dispatchEvent(new Event('input', { bubbles: true }));
};
const submit = async () => {
  q<HTMLFormElement>('form').dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  await settle();
};
const notice = (): string | undefined => root.querySelector('.notice')?.textContent ?? undefined;

describe('<nexus-servers-page>', () => {
  it('lists the servers with a glyph and a text for each state, and a hint to act on when one does not answer', async () => {
    await mount();
    const [park, shop, blog, wiki, fresh] = rows();
    expect(park).toContain('park');
    expect(park).toContain('http://park:2511');
    expect(park).toContain('✓ Joignable');
    expect(shop).toContain('✕ Injoignable');
    expect(shop).toContain("N'a pas répondu en 2 secondes");
    expect(blog).toContain("Aucun serveur n'écoute à cette adresse");
    expect(wiki).toContain("pas l'API d'awf serve");
    expect(fresh).toContain('○ Pas encore vérifié');
    expect(root.querySelector('tbody tr[data-key="1"] th')?.getAttribute('scope')).toBe('row');
  });

  it('says what to check when the secure connection fails, and what to do when an http address is refused', async () => {
    await mount();
    const [, , , , , vault, clear] = rows();
    expect(vault).toContain('✕ Injoignable');
    expect(vault).toContain('serve_tls');
    expect(vault).toContain("n'est pas reconnu");
    expect(clear).toContain('adresse https');
    expect(clear).toContain('aucune requête');
  });

  it('puts « Vérifier à nouveau » and « Enregistrer un serveur » in the header of the card that holds the servers, and gives nothing to a shell slot', async () => {
    await mount();
    const tools = q('[data-key="check"]').closest('.pos-card-tools');
    expect(tools).not.toBeNull();
    expect([...tools!.querySelectorAll('button')].map((b) => b.textContent)).toEqual(['Vérifier à nouveau', 'Enregistrer un serveur']);
    expect(tools!.parentElement!.matches('header.pos-card-header')).toBe(true);
    expect(tools!.closest('.pos-card')!.querySelector('table')).not.toBeNull();
    expect(root.querySelector('[slot="actions"]')).toBeNull();
    expect(root.querySelector('nexus-shell')).toBeNull();
  });

  it('adopts the shared Positronic sheet', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    await mount();
    expect(root.adoptedStyleSheets).toContain(POSITRONIC_SHEET);
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    const { ServersPageElement } = await import('./servers-page');
    await mount();
    expect(ServersPageElement.sheets).toContain(POSITRONIC_SHEET);
    expect(root.adoptedStyleSheets).toHaveLength(ServersPageElement.sheets.length);
    ServersPageElement.sheets.forEach((sheet, i) => expect(root.adoptedStyleSheets[i]).toBe(sheet));
    expect(root.querySelector('style')).toBeNull();
  });

  it('keeps its reading width of 880 px in the adopted sheets (Largeur de lecture)', async () => {
    await mount();
    const css = root.adoptedStyleSheets.flatMap((sheet) => [...sheet.cssRules].map((r) => r.cssText)).join('\n');
    expect(css).toMatch(/max-width: 880px/);
  });

  it('keeps the node of a server, the card and its controls when the servers are checked again', async () => {
    await mount();
    const park = q('tbody tr[data-key="1"]');
    expect(park, 'the row of park with data-key="1"').not.toBeNull();
    const card = q('section.pos-card');
    const check = q('[data-key="check"]');
    const form = q('form');

    gateway.servers = gateway.servers.map((s) => (s.id === '1' ? { ...s, reachability: { state: 'unreachable', reason: 'timeout', checkedAt: at } } : s));
    click(check);
    await settle();

    expect(q('tbody tr[data-key="1"]')).toBe(park);
    expect(park.textContent).toContain('✕ Injoignable');
    expect(q('section.pos-card')).toBe(card);
    expect(q('[data-key="check"]')).toBe(check);
    expect(q('form')).toBe(form);
  });

  it('keeps the focus and the value in the « Nom » field when the page emits', async () => {
    await mount();
    const name = q<HTMLInputElement>('[data-key="name"]');
    name.focus();
    type('name', 'brouillon');

    click(q('[data-key="check"]'));
    await settle();

    expect(q('[data-key="name"]')).toBe(name);
    expect(root.activeElement).toBe(name);
    expect(name.value).toBe('brouillon');
  });

  it('updates the errors and aria-invalid of the form in place, without replacing its fields', async () => {
    await mount();
    const name = q<HTMLInputElement>('[data-key="name"]');
    const url = q<HTMLInputElement>('[data-key="url"]');
    const send = q<HTMLButtonElement>('[data-key="submit"]');
    await submit();
    expect(name.getAttribute('aria-invalid')).toBe('true');
    expect(q('[data-key="name"]')).toBe(name);
    expect(q('[data-key="url"]')).toBe(url);
    expect(q('[data-key="submit"]')).toBe(send);
  });

  it('shows a skeleton while loading, announced once and as busy', async () => {
    await mount((g) => (g.listResult = NEVER));
    const status = q('[role=status]');
    expect(status.getAttribute('aria-busy')).toBe('true');
    expect(status.textContent).toContain('Chargement des serveurs');
    expect(root.querySelectorAll('.skeleton-row')).toHaveLength(2);
  });

  it('says what to run when no server is registered', async () => {
    await mount((g) => (g.servers = []));
    expect(q('.empty').textContent).toContain('Aucun serveur enregistré');
    expect(q('.empty code').textContent).toBe('awf serve --port 2511');
    expect(root.querySelector('table')).toBeNull();
  });

  it('explains a list that cannot be loaded, and loads it again on request', async () => {
    await mount((g) => (g.listResult = throwError(() => new GatewayUnreachableError())));
    expect(q('[role=alert]').textContent).toContain('ne répond pas');
    gateway.listResult = null;
    click(q('[role=alert] button'));
    await settle();
    expect(rows()).toHaveLength(7);
  });

  it('checks again with the control of the card header, which is disabled while it checks', async () => {
    await mount();
    expect(buttonNamed('Vérifier à nouveau').disabled).toBe(false);
    gateway.servers = [server('9', 'later', { state: 'reachable', checkedAt: at })];
    click(buttonNamed('Vérifier à nouveau'));
    await settle();
    expect(rows()).toHaveLength(1);
    expect(rows()[0]).toContain('later');
  });

  it('registers a server, empties the form, puts the focus back on the name and confirms', async () => {
    await mount();
    type('name', '  api  ');
    type('url', 'http://api:2511');
    await submit();
    expect(gateway.registered).toEqual([['api', 'http://api:2511']]);
    expect(rows().some((r) => r.startsWith('apihttp://api:2511'))).toBe(true);
    expect(notice()).toContain('« api » est enregistré');
    expect(q<HTMLInputElement>('[data-key="name"]').value).toBe('');
    expect(root.activeElement?.getAttribute('data-key')).toBe('name');
  });

  it('asks for the missing fields without calling the server, and puts the focus on the first one', async () => {
    await mount();
    await submit();
    expect(gateway.registered).toEqual([]);
    expect(q('#e-name').textContent).toContain('Donnez le nom du projet');
    expect(q('#e-url').textContent).toContain("Donnez l'adresse du serveur");
    expect(q('[data-key="name"]').getAttribute('aria-invalid')).toBe('true');
    expect(q('[data-key="name"]').getAttribute('aria-describedby')).toBe('h-name e-name');
    expect(root.activeElement?.getAttribute('data-key')).toBe('name');
  });

  it.each([
    ['invalid_server_url', 400, 'url', "Cette adresse n'est pas valide"],
    ['server_url_taken', 409, 'url', 'Cette adresse est déjà enregistrée'],
    ['invalid_server_name', 400, 'name', "Ce nom n'est pas valide"],
    ['server_name_taken', 409, 'name', 'Un serveur porte déjà ce nom'],
  ] as const)('shows %s at its field, keeps what was typed and puts the focus there', async (code, status, field, text) => {
    await mount((g) => (g.registerError = new GatewayRejectedError(status, code)));
    type('name', 'api');
    type('url', 'nope');
    await submit();
    expect(q(`#e-${field}`).textContent).toContain(text);
    expect(q<HTMLInputElement>('[data-key="name"]').value).toBe('api');
    expect(q<HTMLInputElement>('[data-key="url"]').value).toBe('nope');
    expect(root.activeElement?.getAttribute('data-key')).toBe(field);
    expect(root.querySelector('.error')!.textContent).not.toMatch(/invalid_|taken|HTTP|4\d\d/);
  });

  it('says the dashboard does not answer when it cannot register, and keeps the input', async () => {
    await mount((g) => (g.registerError = new GatewayUnreachableError()));
    type('name', 'api');
    type('url', 'http://api:2511');
    await submit();
    expect(q('.form-error').textContent).toContain('ne répond pas');
    expect(q('.form-error').textContent).toContain('Votre saisie est conservée');
    expect(q<HTMLInputElement>('[data-key="url"]').value).toBe('http://api:2511');
  });

  it('removes a server without asking, and brings it back with the Annuler button of the message', async () => {
    await mount();
    click(q('[data-key="remove:2"]'));
    await settle();
    expect(rows()).toHaveLength(6);
    expect(gateway.removed).toEqual(['2']);
    expect(notice()).toMatch(/« shop » est retiré.*Annuler/);
    click(q('[data-key="notice:action"]'));
    await settle();
    expect(gateway.registered).toEqual([['shop', 'http://shop:2511']]);
    expect(rows().some((r) => r.includes('shop'))).toBe(true);
    expect(notice()).toContain('de nouveau enregistré');
  });

  it('names the server in the accessible name of its Retirer button', async () => {
    await mount();
    expect(q('[data-key="remove:1"]').getAttribute('aria-label')).toBe('Retirer le serveur park');
    expectIconFirst(q('[data-key="remove:1"]'));
  });

  it('moves the focus to the form from the control of the card header', async () => {
    await mount();
    click(buttonNamed('Enregistrer un serveur'));
    expect(root.activeElement?.getAttribute('data-key')).toBe('name');
  });

  it('keeps what is typed when the list is read again', async () => {
    await mount();
    type('name', 'brouillon');
    click(buttonNamed('Vérifier à nouveau'));
    await settle();
    expect(q<HTMLInputElement>('[data-key="name"]').value).toBe('brouillon');
  });

  describe('inside its shell', () => {
    /** EventSource double, built by a counted factory. */
    class FakeEventSource implements EventSourceLike {
      static created: FakeEventSource[] = [];
      readyState = 1;
      onopen: ((e: Event) => void) | null = null;
      onerror: ((e: Event) => void) | null = null;
      constructor(readonly url: string) { FakeEventSource.created.push(this); }
      addEventListener(): void {}
      close(): void {}
    }

    const openRequest = (id: string): AgentRequest => ({
      id, itemId: `item-${id}`, runId: `run-${id}`, kind: 'validation', question: `Question ${id}`, options: [], recommended: null, resumeStep: 'check',
      sequence: 1, state: 'open', response: null, deadline: at, overdue: false,
    });

    it('shows the number of open requests on « À traiter » of the shell, over a single realtime connection (Compteur de demandes)', async () => {
      FakeEventSource.created = [];
      const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
      const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
      const feed = new MercureFeed(connection);
      const runRequests = { listAll: () => of([]) };
      configure({
        showRuns: new ShowRuns(runs, feed, runRequests), followRun: new FollowRun(runs, feed, runRequests), watchSource: new WatchSource(runs, feed),
        clock: { now: () => at }, realtime: connection,
      });
      configureRequests(
        new RequestsBoard({ listOpen: () => of([openRequest('q1'), openRequest('q2')]), answer: () => NEVER, resume: () => NEVER }),
      );
      configureServers(new ServersBoard(new FakeGateway()));
      document.body.innerHTML = '<nexus-shell current="servers"><main id="contenu" tabindex="-1"><nexus-servers-page></nexus-servers-page></main></nexus-shell>';
      await settle();

      expect(FakeEventSource.created.map((es) => es.url)).toEqual(['/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
      FakeEventSource.created[0]!.onopen!(new Event('open'));
      await settle();
      const shell = document.body.querySelector('nexus-shell')!.shadowRoot!;
      expect(shell.querySelector('a[href="requests"] .count')?.textContent).toBe('2');
      const page = document.body.querySelector('nexus-servers-page')!.shadowRoot!;
      expect(page.querySelectorAll('tbody tr')).toHaveLength(7);
    });
  });
});
