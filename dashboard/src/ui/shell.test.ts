// @vitest-environment jsdom
import { NEVER, of, throwError, type Observable } from 'rxjs';
import { GatewayUnreachableError } from '../application/errors';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard, type RequestsGateway } from '../application/requests';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureRequests } from './requests-services';
import { configure } from './services';
import { AppShellElement, defineShell, DRAWER_MAX_WIDTH, PAGES } from './shell';
import { SourceStatusElement } from './source-status';

/** EventSource double: each one built by the counted factory, with its message listener to emit on. */
class FakeEventSource implements EventSourceLike {
  static created: FakeEventSource[] = [];
  static live = new Set<FakeEventSource>();
  readyState = 1;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  private listener: ((e: MessageEvent<string>) => void) | null = null;
  constructor(readonly url: string) {
    FakeEventSource.created.push(this);
    FakeEventSource.live.add(this);
  }
  addEventListener(_type: 'message', listener: (e: MessageEvent<string>) => void): void {
    this.listener = listener;
  }
  close(): void {
    FakeEventSource.live.delete(this);
  }
  emit(data: string): void {
    this.listener?.({ data, lastEventId: '' } as MessageEvent<string>);
  }
}

const deadline = new Date('2026-11-02T10:00:00Z');
const request = (id: string): AgentRequest => ({
  id, itemId: `item-${id}`, runId: `run-${id}`, kind: 'decision', question: `Question ${id}`, options: ['A', 'B'], recommended: 'A',
  resumeStep: 'check', sequence: 1, state: 'open', response: null, deadline, overdue: false,
});

/** Requests gateway double: counts the reads of the open requests. */
class FakeRequestsGateway implements RequestsGateway {
  open: AgentRequest[] = [];
  listResult: Observable<readonly AgentRequest[]> | null = null;
  reads = 0;
  listOpen = (): Observable<readonly AgentRequest[]> => {
    this.reads++;
    return this.listResult ?? of([...this.open]);
  };
  answer = (): Observable<AgentRequest> => NEVER;
  resume = (): Observable<void> => NEVER;
}

let requests: FakeRequestsGateway;

beforeEach(() => {
  FakeEventSource.created = [];
  FakeEventSource.live.clear();
  const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
  const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
  const feed = new MercureFeed(connection);
  const runRequests = { listAll: () => of([]) };
  configure({
    showRuns: new ShowRuns(runs, feed, runRequests), followRun: new FollowRun(runs, feed, runRequests), watchSource: new WatchSource(runs, feed),
    clock: { now: () => deadline }, realtime: connection,
  });
  requests = new FakeRequestsGateway();
  configureRequests(new RequestsBoard(requests));
});

/** Each call of saveSidebar(), with the data-sidebar of <html> at the time of the call. */
const saved = vi.hoisted(() => [] as Array<{ sidebar: string; attribute: string | null }>);

vi.mock('../infrastructure/local-storage-preferences', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../infrastructure/local-storage-preferences')>();
  return {
    ...actual,
    saveSidebar: (sidebar: 'expanded' | 'rail'): boolean => {
      saved.push({ sidebar, attribute: document.documentElement.getAttribute('data-sidebar') });
      return actual.saveSidebar(sidebar);
    },
  };
});

/**
 * Simulated matchMedia: prefers-reduced-motion matches when the test sets it, and `(max-width: Npx)` matches when the
 * simulated window is at most N px wide. `resizeTo()` notifies the lists whose result changes.
 */
let reducedMotion = false;
let darkSystem = false;
let viewportWidth = 1200;
const mediaQueries: string[] = [];
type ChangeListener = (event: MediaQueryListEvent) => void;
const mediaLists: Array<{ list: MediaQueryList; listeners: Set<ChangeListener> }> = [];

const queryMatches = (query: string): boolean => {
  if (query.includes('prefers-reduced-motion: reduce')) return reducedMotion;
  if (query.includes('prefers-color-scheme: dark')) return darkSystem;
  const max = /\(max-width:\s*(\d+)px\)/.exec(query);
  return max !== null && viewportWidth <= Number(max[1]);
};

Object.defineProperty(window, 'matchMedia', {
  configurable: true,
  writable: true,
  value: (query: string): MediaQueryList => {
    mediaQueries.push(query);
    const listeners = new Set<ChangeListener>();
    const list = {
      get matches() {
        return queryMatches(query);
      },
      media: query,
      onchange: null,
      addEventListener: (type: string, listener: ChangeListener) => {
        if (type === 'change') listeners.add(listener);
      },
      removeEventListener: (type: string, listener: ChangeListener) => {
        if (type === 'change') listeners.delete(listener);
      },
      addListener: (listener: ChangeListener) => listeners.add(listener),
      removeListener: (listener: ChangeListener) => listeners.delete(listener),
      dispatchEvent: () => false,
    } as unknown as MediaQueryList;
    mediaLists.push({ list, listeners });
    return list;
  },
});

/** Changes the width of the simulated window and fires `change` on every list whose result changes. */
const resizeTo = (width: number): void => {
  const before = mediaLists.map(({ list }) => list.matches);
  viewportWidth = width;
  mediaLists.forEach(({ list, listeners }, i) => {
    if (list.matches === before[i]) return;
    const event = { matches: list.matches, media: list.media } as MediaQueryListEvent;
    listeners.forEach((listener) => listener(event));
    (list.onchange as ChangeListener | null)?.(event);
  });
};

defineShell();
if (customElements.get('nexus-source-status') === undefined) customElements.define('nexus-source-status', SourceStatusElement);

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));

/** Two frames: the MutationObserver adds a microtask hop before the render is scheduled. */
const settle = async (): Promise<void> => {
  await frame();
  await frame();
};

const host = (): HTMLElement => document.body.firstElementChild as HTMLElement;

const mount = async (html: string): Promise<ShadowRoot> => {
  document.body.innerHTML = html;
  await settle();
  return host().shadowRoot!;
};

/** Text of the shell sheets, read from the `static sheets` of the element. */
const sheetText = (): string =>
  ((AppShellElement as unknown as { sheets?: CSSStyleSheet[] }).sheets ?? [])
    .flatMap((sheet) => [...sheet.cssRules].map((rule) => rule.cssText))
    .join('\n');

const mainNav = (root: ShadowRoot): Element | null => root.querySelector('nav[aria-label="Navigation principale"]');

/** Segments of the breadcrumb, joined as the reader sees them. */
const breadcrumb = (root: ShadowRoot): string =>
  [...root.querySelectorAll('nav[aria-label="Fil d\'Ariane"] li')].map((li) => li.textContent!.trim()).join(' / ');

const topbarHeading = (root: ShadowRoot): string | null => root.querySelector('.topbar h1')?.textContent ?? null;

afterEach(() => {
  document.body.innerHTML = '';
});

describe('<nexus-shell>', () => {
  it('shows the brand and one link per page, and marks the current page', async () => {
    const root = await mount('<nexus-shell current="servers"></nexus-shell>');
    expect(mainNav(root)).not.toBeNull();
    const links = [...mainNav(root)!.querySelectorAll('a')];
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual(PAGES.map((p) => [p.label, p.href]));
    expect(links.filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.textContent)).toEqual(['Serveurs']);
    expect(root.querySelector('.brand svg.logo')!.getAttribute('aria-hidden')).toBe('true');
  });

  describe('edition', () => {
    afterEach(() => document.documentElement.removeAttribute('data-edition'));

    it.each([
      [null, 'Solo'],
      ['solo', 'Solo'],
      ['nexus', 'Nexus'],
      ['cloud', 'Solo'],
    ])('shows « Hey Susan. » and the product label of the data-edition of the page, and names the logo link after it (%s, Logo en Solo)', async (edition, product) => {
      if (edition !== null) document.documentElement.setAttribute('data-edition', edition);
      const root = await mount('<nexus-shell></nexus-shell>');
      const brand = root.querySelector('.brand');
      expect(brand).not.toBeNull();
      expect(brand!.querySelector('.name')?.textContent).toBe('Hey Susan.');
      expect(brand!.querySelector('.name .dot')?.textContent).toBe('.');
      expect(brand!.querySelector('.product')?.textContent).toBe(`${product} Dashboard`);
      expect(brand!.getAttribute('aria-label')).toBe(`Hey Susan ${product} Dashboard`);
      expect(topbarHeading(root)).toBe(`Susan ${product} Dashboard`);
    });

    it.each([
      [null, 'Susan'],
      ['solo', 'Solo'],
      ['nexus', 'Nexus'],
      ['cloud', 'Solo'],
    ])('starts the breadcrumb with the edition of the page, « Susan » without data-edition (%s, %s)', async (edition, first) => {
      if (edition !== null) document.documentElement.setAttribute('data-edition', edition);
      const root = await mount('<nexus-shell current="board"></nexus-shell>');
      expect(breadcrumb(root)).toBe(`${first} / Tableau`);
      expect(topbarHeading(root)).toBe('Tableau');
    });
  });

  it('styles the logo with the accent on the dot of « Hey Susan. », and the product label in 12 px muted', () => {
    const css = sheetText();
    expect(css).toMatch(/\.dot \{[^}]*color: var\(--pos-accent\)/);
    expect(css).toMatch(/\.name \{[^}]*font-weight: 600/);
    expect(css).toMatch(/\.name \{[^}]*font-size: 20px/);
    expect(css).toMatch(/\.product \{[^}]*font-size: 12px/);
    expect(css).toMatch(/\.product \{[^}]*color: var\(--pos-muted\)/);
  });

  it('adopts its sheets instead of rendering a <style> in its root', async () => {
    const root = await mount('<nexus-shell></nexus-shell>');
    expect(sheetText()).not.toBe('');
    expect(root.querySelector('style')).toBeNull();
    expect(root.adoptedStyleSheets.length).toBeGreaterThan(0);
  });

  it('draws the accent of the Positronic tokens at the top of the window and on the current page, with no accent of its own', () => {
    const css = sheetText();
    expect(css).toContain('--pos-accent');
    expect(css).toContain('border-top: 3px solid var(--pos-accent)');
    expect(css).toMatch(/nav a\[aria-current="page"\] \{[^}]*color: var\(--pos-accent-strong\)/);
    expect(css).not.toContain('--edition-accent');
  });

  it('reads every value of its sheet from the --pos-* tokens, without an old token or a colour of its own', () => {
    const css = sheetText();
    expect(css).not.toBe('');
    expect(css.match(/var\(--(?!pos-)[\w-]+/g)).toBeNull();
    expect(css.match(/#[0-9a-f]{3,8}\b/gi)).toBeNull();
  });

  // Scenario "Durations read from the tokens": the brand press and the drawer read their duration tokens.
  it('reads the press and drawer durations from --pos-dur-press, --pos-dur-drawer-in and --pos-dur-drawer-out', () => {
    const css = sheetText();
    expect(css).toMatch(/\.brand\s*\{[^}]*transform\s+var\(--pos-dur-press\)/);
    expect(css).toMatch(/transform\s+var\(--pos-dur-drawer-out\)/);
    expect(css).toMatch(/visibility\s+0s\s+var\(--pos-dur-drawer-out\)/);
    expect(css).toMatch(/transform\s+var\(--pos-dur-drawer-in\)/);
    expect(css).toMatch(/opacity\s+var\(--pos-dur-drawer-out\)\s+ease/);
    expect(css).toMatch(/transition-duration\s*:\s*var\(--pos-dur-drawer-in\)/);
  });

  // Scenario "Layers read from the tokens": the stacked elements of the shell read their layer tokens.
  it('stacks the top bar, the tooltip, the scrim and the drawer on the layer tokens', () => {
    const css = sheetText();
    expect(css).toMatch(/\.topbar\s*\{[^}]*z-index\s*:\s*var\(--pos-z-topbar\)/);
    expect(css).toMatch(/\.tooltip\s*\{[^}]*z-index\s*:\s*var\(--pos-z-tooltip\)/);
    expect(css).toMatch(/\.scrim\s*\{[^}]*z-index\s*:\s*var\(--pos-z-nav-scrim\)/);
    expect(css).toMatch(/aside\s*\{[^}]*z-index\s*:\s*var\(--pos-z-nav-drawer\)/);
  });

  it('names the page with a visible heading in the top bar, and labels the navigation', async () => {
    const root = await mount('<nexus-shell current="editor"></nexus-shell>');
    expect(topbarHeading(root)).toBe('Éditeur de workflows');
    expect(root.querySelector('h1.sr-only')).toBeNull();
    expect(mainNav(root)).not.toBeNull();
  });

  it('reads « Susan / À traiter par vous » in the breadcrumb and the heading of a page without crumb', async () => {
    const root = await mount('<nexus-shell current="requests"></nexus-shell>');
    expect(breadcrumb(root)).toBe('Susan / À traiter par vous');
    expect(topbarHeading(root)).toBe('À traiter par vous');
  });

  it('reads « Susan / Tableau de bord / Run 01JD8K2 » in the breadcrumb of a run, and « Run 01JD8K2 » in the heading', async () => {
    const root = await mount('<nexus-shell current="dashboard" crumb="01JD8K2"></nexus-shell>');
    expect(breadcrumb(root)).toBe('Susan / Tableau de bord / Run 01JD8K2');
    expect(topbarHeading(root)).toBe('Run 01JD8K2');
  });

  it('reads « Susan / Clients / acme » with « Clients » linked to its page, and « acme » in mono in the heading, for a subject', async () => {
    const root = await mount('<nexus-shell current="clients" subject="acme"></nexus-shell>');
    expect(breadcrumb(root)).toBe('Susan / Clients / acme');
    const link = root.querySelector<HTMLAnchorElement>('nav[aria-label="Fil d\'Ariane"] a');
    expect(link?.textContent).toBe('Clients');
    expect(link?.getAttribute('href')).toBe('clients');
    expect(topbarHeading(root)).toBe('acme');
    expect(root.querySelector('.topbar h1')?.classList.contains('subject')).toBe(true);
    host().removeAttribute('subject');
    await settle();
    expect(breadcrumb(root)).toBe('Susan / Clients');
    expect(root.querySelector('nav[aria-label="Fil d\'Ariane"] a')).toBeNull();
    expect(root.querySelector('.topbar h1')?.classList.contains('subject')).toBe(false);
  });

  it('reads « Susan / Backlog / Budget » in the breadcrumb of the Budget page, and « Budget » in the heading (Budget page)', async () => {
    const root = await mount('<nexus-shell current="backlog" crumb="Budget"></nexus-shell>');
    expect(breadcrumb(root)).toBe('Susan / Backlog / Budget');
    expect(topbarHeading(root)).toBe('Budget');
  });

  it('shows a crumb that contains < as text, without creating an element', async () => {
    const root = await mount('<nexus-shell current="dashboard"></nexus-shell>');
    host().setAttribute('crumb', '<b>x</b>');
    await settle();
    expect(topbarHeading(root)).toBe('Run <b>x</b>');
    expect(breadcrumb(root)).toBe('Susan / Tableau de bord / Run <b>x</b>');
    expect(root.querySelector('b')).toBeNull();
  });

  it('keeps its sidebar, navigation and heading nodes when the crumb changes', async () => {
    const root = await mount('<nexus-shell current="dashboard" crumb="01JD8K2"></nexus-shell>');
    const sidebar = root.querySelector('aside');
    const links = [...root.querySelectorAll('nav[aria-label="Navigation principale"] a')];
    const heading = root.querySelector('.topbar h1');
    expect(sidebar).not.toBeNull();
    expect(heading).not.toBeNull();
    host().setAttribute('crumb', '01JD9ZZ');
    await settle();
    expect(topbarHeading(root)).toBe('Run 01JD9ZZ');
    expect(root.querySelector('aside')).toBe(sidebar);
    expect(links.length).toBe(PAGES.length);
    root.querySelectorAll('nav[aria-label="Navigation principale"] a').forEach((a, i) => expect(a).toBe(links[i]));
    expect(root.querySelector('.topbar h1')).toBe(heading);
  });

  it('lists « Backlog » at backlog right after « À traiter » in the navigation, and marks it current on the Backlog page (Backlog page)', async () => {
    const root = await mount('<nexus-shell current="backlog"></nexus-shell>');
    const links = [...mainNav(root)!.querySelectorAll('a')];
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['Tableau de bord', './'],
      ['Éditeur', 'editor'],
      ['À traiter', 'requests'],
      ['Backlog', 'backlog'],
      ['Tableau', 'board'],
      ['Clients', 'clients'],
      ['Coûts', 'costs'],
      ['Serveurs', 'servers'],
    ]);
    expect(links.filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.textContent)).toEqual(['Backlog']);
  });

  it('lists « Tableau » at board right after « Backlog » in the navigation, and marks it current on the board page (Change board page)', async () => {
    const root = await mount('<nexus-shell current="board"></nexus-shell>');
    const links = [...mainNav(root)!.querySelectorAll('a')];
    const labels = links.map((a) => a.textContent);
    expect(labels.indexOf('Tableau')).toBe(labels.indexOf('Backlog') + 1);
    expect(links.find((a) => a.textContent === 'Tableau')?.getAttribute('href')).toBe('board');
    expect(links.filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.textContent)).toEqual(['Tableau']);
  });

  it('lists « Coûts » at costs after « Backlog » and « Tableau » in the navigation, and marks it current on the Costs page (Costs page)', async () => {
    const root = await mount('<nexus-shell current="costs"></nexus-shell>');
    const links = [...mainNav(root)!.querySelectorAll('a')];
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['Tableau de bord', './'],
      ['Éditeur', 'editor'],
      ['À traiter', 'requests'],
      ['Backlog', 'backlog'],
      ['Tableau', 'board'],
      ['Clients', 'clients'],
      ['Coûts', 'costs'],
      ['Serveurs', 'servers'],
    ]);
    expect(links.filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.textContent)).toEqual(['Coûts']);
  });

  it('lists « Clients » at clients right after « Tableau », with an icon hidden from assistive technologies, and marks it current on the Clients page (Clients page)', async () => {
    const root = await mount('<nexus-shell current="clients"></nexus-shell>');
    const links = [...mainNav(root)!.querySelectorAll('a')];
    const labels = links.map((a) => a.textContent);
    expect(labels.indexOf('Clients')).toBe(labels.indexOf('Tableau') + 1);
    const clients = links.find((a) => a.textContent === 'Clients')!;
    expect(clients.getAttribute('href')).toBe('clients');
    const icon = clients.querySelector('.pos-icon');
    expect(icon?.getAttribute('aria-hidden')).toBe('true');
    expect(icon?.querySelector('svg')?.getAttribute('stroke')).toBe('currentColor');
    expect(links.filter((a) => a.getAttribute('aria-current') === 'page').map((a) => a.textContent)).toEqual(['Clients']);
    expect(breadcrumb(root)).toBe('Susan / Clients');
  });

  it('shows a distinct stroked icon, hidden from assistive technologies, before the label of every navigation entry', async () => {
    const root = await mount('<nexus-shell current="dashboard"></nexus-shell>');
    const links = [...mainNav(root)!.querySelectorAll('a')];
    expect(links).toHaveLength(PAGES.length);
    for (const a of links) {
      const icon = a.firstElementChild;
      expect(icon?.classList.contains('pos-icon'), a.textContent!).toBe(true);
      expect(icon?.getAttribute('aria-hidden'), a.textContent!).toBe('true');
      expect(icon?.querySelector('svg')?.getAttribute('stroke'), a.textContent!).toBe('currentColor');
      expect(a.querySelector('.label')?.textContent).toBe(a.textContent!.trim());
    }
    expect(new Set(links.map((a) => a.querySelector('.pos-icon')!.innerHTML)).size).toBe(PAGES.length);
  });

  it('follows the current attribute when it changes', async () => {
    const root = await mount('<nexus-shell current="dashboard"></nexus-shell>');
    host().setAttribute('current', 'editor');
    await settle();
    expect(mainNav(root)?.querySelector('[aria-current="page"]')?.textContent).toBe('Éditeur');
  });

  it('marks no page as current when it is given none', async () => {
    const root = await mount('<nexus-shell></nexus-shell>');
    expect(mainNav(root)).not.toBeNull();
    expect(mainNav(root)!.querySelector('[aria-current]')).toBeNull();
  });

  it('has no slot for the controls of the page, and assigns the <main> to its default slot', async () => {
    const root = await mount('<nexus-shell current="dashboard"><main>Contenu</main></nexus-shell>');
    expect(root.querySelector('slot[name="actions"]')).toBeNull();
    const content = root.querySelector('slot:not([name])') as HTMLSlotElement | null;
    expect(content).not.toBeNull();
    expect(content!.assignedElements().map((e) => e.tagName)).toEqual(['MAIN']);
  });

  describe('blur of the top bar', () => {
    const scrollTo = (y: number): void => {
      Object.defineProperty(window, 'scrollY', { value: y, configurable: true });
      window.dispatchEvent(new Event('scroll'));
    };

    afterEach(() => Object.defineProperty(window, 'scrollY', { value: 0, configurable: true }));

    it('keeps the top bar sticky, and blurs it only once the page has scrolled', () => {
      const css = sheetText();
      expect(css).toMatch(/\.topbar \{[^}]*position: sticky/);
      const blurred = css.split('\n').filter((rule) => rule.includes('backdrop-filter'));
      expect(blurred).toEqual([':host([data-scrolled]) .topbar { backdrop-filter: blur(12px); }']);
    });

    it('sets data-scrolled when the page scrolls by 200 px, and removes it back at the top', async () => {
      await mount('<nexus-shell current="dashboard"></nexus-shell>');
      expect(host().hasAttribute('data-scrolled')).toBe(false);
      scrollTo(200);
      expect(host().hasAttribute('data-scrolled')).toBe(true);
      scrollTo(0);
      expect(host().hasAttribute('data-scrolled')).toBe(false);
    });
  });

  describe('collapsible sidebar', () => {
    const html = document.documentElement;

    /** The collapse button, found by its accessible name. */
    const toggle = (root: ShadowRoot): HTMLButtonElement => {
      const button = [...root.querySelectorAll('button')].find(
        (b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === 'Replier la barre latérale',
      );
      expect(button).toBeDefined();
      return button!;
    };

    const sidebar = (root: ShadowRoot): HTMLElement => {
      const id = toggle(root).getAttribute('aria-controls');
      expect(id).toBeTruthy();
      const element = root.getElementById(id!);
      expect(element).not.toBeNull();
      return element!;
    };

    const entry = (root: ShadowRoot, label: string): HTMLAnchorElement =>
      [...mainNav(root)!.querySelectorAll('a')].find((a) => a.textContent!.trim() === label)!;

    const visibleTooltip = (root: ShadowRoot): string | null => {
      const tip = [...root.querySelectorAll('[role="tooltip"]')].find((t) => !t.hasAttribute('hidden'));
      return tip ? tip.textContent!.trim() : null;
    };

    const pointerClick = (target: Element): void => {
      target.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, composed: true, detail: 1 }));
      target.dispatchEvent(new MouseEvent('click', { bubbles: true, composed: true, detail: 1 }));
    };

    const pointerOver = (target: Element): void => {
      for (const type of ['pointerover', 'mouseover']) target.dispatchEvent(new MouseEvent(type, { bubbles: true, composed: true }));
      for (const type of ['pointerenter', 'mouseenter']) target.dispatchEvent(new MouseEvent(type));
    };

    const press = (target: Element, modifiers: KeyboardEventInit = {}): KeyboardEvent => {
      const event = new KeyboardEvent('keydown', { key: '[', bubbles: true, composed: true, cancelable: true, ...modifiers });
      target.dispatchEvent(event);
      return event;
    };

    /** A shell with a link of the page in its content, the focus on that link. */
    const mountWithPageLink = async (): Promise<{ root: ShadowRoot; pageLink: HTMLAnchorElement }> => {
      const root = await mount('<nexus-shell current="servers"><main><a href="#runs" id="page-link">Runs</a></main></nexus-shell>');
      const pageLink = document.getElementById('page-link') as HTMLAnchorElement;
      pageLink.focus();
      return { root, pageLink };
    };

    afterEach(() => {
      vi.useRealTimers();
      html.removeAttribute('data-sidebar');
      localStorage.clear();
      saved.length = 0;
      reducedMotion = false;
    });

    it('collapses to the rail when « Replier la barre latérale » is clicked, with aria-expanded and aria-controls on the button and data-animating during the transition', async () => {
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      const button = toggle(root);
      expect(button.getAttribute('aria-expanded')).toBe('true');
      pointerClick(button);
      expect(html.getAttribute('data-sidebar')).toBe('rail');
      expect(button.getAttribute('aria-expanded')).toBe('false');
      expect(sidebar(root).tagName).toBe('ASIDE');
      expect(host().hasAttribute('data-animating')).toBe(true);
      sidebar(root).dispatchEvent(new Event('transitionend', { bubbles: true }));
      expect(host().hasAttribute('data-animating')).toBe(false);
    });

    it('collapses without data-animating when prefers-reduced-motion is reduce', async () => {
      reducedMotion = true;
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      pointerClick(toggle(root));
      expect(html.getAttribute('data-sidebar')).toBe('rail');
      expect(toggle(root).getAttribute('aria-expanded')).toBe('false');
      expect(host().hasAttribute('data-animating')).toBe(false);
    });

    it('emits shell-resized, bubbling and composed, once per transition of the sidebar', async () => {
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      const events: Event[] = [];
      document.addEventListener('shell-resized', (e) => events.push(e));
      pointerClick(toggle(root));
      entry(root, 'Serveurs').dispatchEvent(new Event('transitionend', { bubbles: true }));
      sidebar(root).dispatchEvent(new Event('transitionend', { bubbles: true }));
      expect(events).toHaveLength(1);
      expect(events[0]!.bubbles).toBe(true);
      expect(events[0]!.composed).toBe(true);
    });

    it('keeps the icon of every entry visible in the rail, and names the entry by its tooltip', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root } = await mountWithPageLink();
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      for (const { label } of PAGES) {
        const a = entry(root, label);
        expect(a.querySelector('.pos-icon svg'), label).not.toBeNull();
        a.focus();
        vi.advanceTimersByTime(400);
        expect(visibleTooltip(root)).toBe(label);
      }
    });

    it('makes the sources card compact while the sidebar is a rail, both ways, and from a rail restored at load', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root } = await mountWithPageLink();
      const status = root.querySelector('nexus-source-status')!;
      expect(status.hasAttribute('compact')).toBe(true);
      pointerClick(toggle(root));
      expect(status.hasAttribute('compact')).toBe(false);
      expect(status.shadowRoot!.querySelector('.tile')!.hasAttribute('tabindex')).toBe(false);
      pointerClick(toggle(root));
      expect(status.hasAttribute('compact')).toBe(true);
    });

    it('shows the summary of the sources card in the tooltip 400 ms after the focus reaches its tile in the rail', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root } = await mountWithPageLink();
      await settle();
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      const status = root.querySelector<SourceStatusElement>('nexus-source-status')!;
      const tile = status.shadowRoot!.querySelector<HTMLElement>('.tile')!;
      expect(tile.getAttribute('tabindex')).toBe('0');
      tile.focus();
      vi.advanceTimersByTime(399);
      expect(visibleTooltip(root)).toBeNull();
      vi.advanceTimersByTime(1);
      expect(status.summary).toMatch(/^Sources : /);
      expect(visibleTooltip(root)).toBe(status.summary);
    });

    it('shows the tooltip « Serveurs » 400 ms after the focus comes from the page to the entry of the rail, and not before', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root } = await mountWithPageLink();
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      const servers = entry(root, 'Serveurs');
      servers.focus();
      vi.advanceTimersByTime(399);
      expect(visibleTooltip(root)).toBeNull();
      vi.advanceTimersByTime(1);
      expect(visibleTooltip(root)).toBe('Serveurs');
      expect(servers.getAttribute('aria-label') ?? servers.textContent!.trim()).toBe('Serveurs');
    });

    it('shows the tooltip « À traiter » without delay when the pointer moves to it inside the sidebar after the tooltip « Serveurs »', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root } = await mountWithPageLink();
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      entry(root, 'Serveurs').focus();
      vi.advanceTimersByTime(400);
      expect(visibleTooltip(root)).toBe('Serveurs');
      pointerOver(entry(root, 'À traiter'));
      expect(visibleTooltip(root)).toBe('À traiter');
    });

    it('waits 400 ms again once the focus has left the sidebar', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const { root, pageLink } = await mountWithPageLink();
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      entry(root, 'Serveurs').focus();
      vi.advanceTimersByTime(400);
      expect(visibleTooltip(root)).toBe('Serveurs');
      pageLink.focus();
      entry(root, 'À traiter').focus();
      expect(visibleTooltip(root)).toBeNull();
      vi.advanceTimersByTime(400);
      expect(visibleTooltip(root)).toBe('À traiter');
    });

    it('toggles the sidebar on [ from a link of the page, aria-expanded following, without data-animating', async () => {
      const { root, pageLink } = await mountWithPageLink();
      press(pageLink);
      expect(html.getAttribute('data-sidebar')).toBe('rail');
      expect(toggle(root).getAttribute('aria-expanded')).toBe('false');
      expect(host().hasAttribute('data-animating')).toBe(false);
      press(pageLink);
      expect(html.hasAttribute('data-sidebar')).toBe(false);
      expect(toggle(root).getAttribute('aria-expanded')).toBe('true');
    });

    it('toggles the sidebar on [ with exactly Ctrl and Alt (AltGr)', async () => {
      const { root, pageLink } = await mountWithPageLink();
      press(pageLink, { ctrlKey: true, altKey: true });
      expect(toggle(root).getAttribute('aria-expanded')).toBe('false');
    });

    it.each([
      ['Meta', { metaKey: true }],
      ['Ctrl without Alt', { ctrlKey: true }],
      ['Alt without Ctrl', { altKey: true }],
      ['Ctrl+Alt+Shift', { ctrlKey: true, altKey: true, shiftKey: true }],
    ])('leaves the sidebar as it is on %s+[', async (_name, modifiers) => {
      const { root, pageLink } = await mountWithPageLink();
      press(pageLink, modifiers);
      expect(toggle(root).getAttribute('aria-expanded')).toBe('true');
      expect(html.hasAttribute('data-sidebar')).toBe(false);
    });

    it('leaves the sidebar as it is, and lets the character through, when [ is typed in an input inside the shadow root of a page element', async () => {
      if (customElements.get('test-page-field') === undefined) {
        customElements.define(
          'test-page-field',
          class extends HTMLElement {
            constructor() {
              super();
              this.attachShadow({ mode: 'open' }).append(document.createElement('input'));
            }
          },
        );
      }
      const root = await mount('<nexus-shell current="requests"><main><test-page-field></test-page-field></main></nexus-shell>');
      const input = document.querySelector('test-page-field')!.shadowRoot!.querySelector('input')!;
      input.focus();
      const event = press(input);
      expect(event.defaultPrevented).toBe(false);
      expect(toggle(root).getAttribute('aria-expanded')).toBe('true');
      expect(html.hasAttribute('data-sidebar')).toBe(false);
    });

    it('sets data-sidebar on <html> before it saves the choice, and stores pos-sidebar=rail', async () => {
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      pointerClick(toggle(root));
      expect(saved).toEqual([{ sidebar: 'rail', attribute: 'rail' }]);
      expect(localStorage.getItem('pos-sidebar')).toBe('rail');
      pointerClick(toggle(root));
      expect(saved).toEqual([
        { sidebar: 'rail', attribute: 'rail' },
        { sidebar: 'expanded', attribute: null },
      ]);
      expect(localStorage.getItem('pos-sidebar')).toBeNull();
    });

    it('opens collapsed, without transition, on a page loaded with data-sidebar="rail" on <html>', async () => {
      html.setAttribute('data-sidebar', 'rail');
      const root = await mount('<nexus-shell current="requests"></nexus-shell>');
      expect(toggle(root).getAttribute('aria-expanded')).toBe('false');
      expect(host().hasAttribute('data-animating')).toBe(false);
      expect(saved).toEqual([]);
    });

    it('keeps the accessible name « Hey Susan Nexus Dashboard » on the logo link of the Nexus edition once the sidebar is a rail (Logo en Nexus, barre repliée)', async () => {
      html.setAttribute('data-edition', 'nexus');
      html.setAttribute('data-sidebar', 'rail');
      try {
        const root = await mount('<nexus-shell current="dashboard"></nexus-shell>');
        expect(toggle(root).getAttribute('aria-expanded')).toBe('false');
        const brand = root.querySelector('.brand');
        expect(brand!.querySelector('svg.logo')).not.toBeNull();
        expect(brand!.getAttribute('aria-label')).toBe('Hey Susan Nexus Dashboard');
      } finally {
        html.removeAttribute('data-edition');
      }
    });
  });

  describe('navigation drawer under 960 px', () => {
    const html = document.documentElement;

    /** The menu button, found by its accessible name « Menu ». */
    const menuButton = (root: ShadowRoot): HTMLButtonElement => {
      const button = [...root.querySelectorAll('button')].find((b) => (b.getAttribute('aria-label') ?? b.textContent!.trim()) === 'Menu');
      expect(button).toBeDefined();
      return button!;
    };

    const entries = (root: ShadowRoot): HTMLAnchorElement[] => [...mainNav(root)!.querySelectorAll('a')];

    const key = (target: Element, init: KeyboardEventInit): KeyboardEvent => {
      const event = new KeyboardEvent('keydown', { bubbles: true, composed: true, cancelable: true, ...init });
      target.dispatchEvent(event);
      return event;
    };

    /** True when the element or one of its ancestors in the flat tree (slot, then shadow host) carries `inert`. */
    const inert = (element: Element): boolean => {
      let node: Node | null = element;
      while (node !== null) {
        if (node instanceof Element && node.hasAttribute('inert')) return true;
        node = node instanceof Element && node.assignedSlot !== null ? node.assignedSlot : node.parentNode instanceof ShadowRoot ? node.parentNode.host : node.parentNode;
      }
      return false;
    };

    /** A shell opened at the given width, with a <main> in its content. */
    const mountAt = async (width: number): Promise<ShadowRoot> => {
      viewportWidth = width;
      return mount('<nexus-shell current="servers"><main id="content">Contenu</main></nexus-shell>');
    };

    /** Opens the drawer from the menu button, as a keyboard activation (click with detail 0). */
    const openDrawer = async (root: ShadowRoot): Promise<void> => {
      menuButton(root).focus();
      menuButton(root).click();
      await settle();
    };

    afterEach(() => {
      viewportWidth = 1200;
      mediaQueries.length = 0;
      mediaLists.length = 0;
      html.removeAttribute('data-sidebar');
      localStorage.clear();
      saved.length = 0;
    });

    it('opens the drawer from the menu button with the focus on its first entry and inert on the main content and the top bar, then closes it on Escape, removes inert and gives the focus back to the menu button', async () => {
      const root = await mountAt(800);
      const button = menuButton(root);
      const main = document.getElementById('content')!;
      const topbar = root.querySelector('.topbar')!;
      expect(button.getAttribute('aria-expanded')).toBe('false');

      await openDrawer(root);
      expect(button.getAttribute('aria-expanded')).toBe('true');
      expect(root.activeElement).toBe(entries(root)[0]);
      expect(inert(main)).toBe(true);
      expect(inert(topbar)).toBe(true);
      expect(inert(entries(root)[0]!)).toBe(false);

      key(entries(root)[0]!, { key: 'Escape' });
      await settle();
      expect(button.getAttribute('aria-expanded')).toBe('false');
      expect(inert(main)).toBe(false);
      expect(inert(topbar)).toBe(false);
      expect(root.activeElement).toBe(button);
    });

    it('moves the focus from the last entry of the open drawer back to its first entry on Tab', async () => {
      const root = await mountAt(800);
      await openDrawer(root);
      const links = entries(root);
      links[links.length - 1]!.focus();
      const event = key(links[links.length - 1]!, { key: 'Tab' });
      expect(event.defaultPrevented).toBe(true);
      expect(root.activeElement).toBe(links[0]);
    });

    it('moves the focus from the first entry of the open drawer to its last entry on Shift+Tab', async () => {
      const root = await mountAt(800);
      await openDrawer(root);
      const links = entries(root);
      links[0]!.focus();
      const event = key(links[0]!, { key: 'Tab', shiftKey: true });
      expect(event.defaultPrevented).toBe(true);
      expect(root.activeElement).toBe(links[links.length - 1]);
    });

    it('hides the sidebar and shows the menu button once the window goes from 1 200 to 900 px with pos-sidebar=rail, and the open drawer shows the full labels', async () => {
      localStorage.setItem('pos-sidebar', 'rail');
      html.setAttribute('data-sidebar', 'rail');
      const root = await mountAt(1200);
      expect(DRAWER_MAX_WIDTH).toBe(959);
      expect(mediaQueries).toContain('(max-width: 959px)');
      expect(sheetText()).toMatch(/@media \(max-width: 959px\) \{[^]*aside/);
      expect(host().hasAttribute('data-rail')).toBe(true);
      expect(menuButton(root).hidden).toBe(true);

      resizeTo(900);
      await settle();
      expect(menuButton(root).hidden).toBe(false);
      expect(host().hasAttribute('data-rail')).toBe(false);
      expect(root.querySelector('nexus-source-status')!.hasAttribute('compact')).toBe(false);

      await openDrawer(root);
      expect(menuButton(root).getAttribute('aria-expanded')).toBe('true');
      expect(entries(root).map((a) => a.textContent!.trim())).toEqual(PAGES.map((p) => p.label));
      expect(host().hasAttribute('data-rail')).toBe(false);
      expect(localStorage.getItem('pos-sidebar')).toBe('rail');
    });
  });

  describe('counter of « À traiter » and sources card', () => {
    /** Lets the debounce of the requests feed (50 ms) pass, then the render. */
    const debounce = async (): Promise<void> => {
      await new Promise((r) => setTimeout(r, 80));
      await settle();
    };

    const requestsEntry = (root: ShadowRoot): HTMLAnchorElement =>
      [...mainNav(root)!.querySelectorAll('a')].find((a) => a.getAttribute('href') === 'requests')!;

    /** The number shown on « À traiter », or null when the counter is hidden or empty. */
    const counter = (root: ShadowRoot): string | null => {
      const count = requestsEntry(root).querySelector<HTMLElement>('.count');
      return count === null || count.hidden || count.textContent === '' ? null : count.textContent;
    };

    const accessibleName = (root: ShadowRoot): string => {
      const entry = requestsEntry(root);
      return entry.getAttribute('aria-label') ?? entry.textContent!.trim();
    };

    const source = (): FakeEventSource => {
      expect(FakeEventSource.live.size).toBe(1);
      return [...FakeEventSource.live][0]!;
    };

    const answered = (id: string): string => JSON.stringify({ type: 'request.answered', requestId: id, at: '2026-11-02T09:30:00Z' });

    it('shows 3 then 2 on « À traiter », and says the number in its accessible name, once one of three requests is answered (Compteur de demandes)', async () => {
      requests.open = [request('q1'), request('q2'), request('q3')];
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      source().onopen!(new Event('open'));
      await settle();
      expect(counter(root)).toBe('3');
      expect(accessibleName(root)).toContain('3 demandes');

      requests.open = requests.open.slice(1);
      source().emit(answered('q1'));
      await debounce();
      expect(counter(root)).toBe('2');
      expect(accessibleName(root)).toContain('2 demandes');
    });

    it.each([
      ['loading', (): Observable<readonly AgentRequest[]> => NEVER],
      ['failed', (): Observable<readonly AgentRequest[]> => throwError(() => new GatewayUnreachableError())],
    ])('hides the counter while the list is %s, the connection being connected', async (_view, list) => {
      requests.open = [request('q1')];
      requests.listResult = list();
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      source().onopen!(new Event('open'));
      await settle();
      expect(requests.reads).toBe(1);
      expect(counter(root)).toBeNull();
    });

    it('hides the counter while the connection is not connected, then reads the list again and shows 1 once it is back (Flux coupé, Coupure du flux)', async () => {
      requests.open = [request('q1'), request('q2')];
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      expect(counter(root)).toBeNull(); // connecting
      source().onopen!(new Event('open'));
      await settle();
      expect(counter(root)).toBe('2');
      expect(requests.reads).toBe(1);

      source().onerror!(new Event('error'));
      await settle();
      expect(counter(root)).toBeNull();

      requests.open = requests.open.slice(1); // answered during the cut, no message received
      source().onopen!(new Event('open'));
      await settle();
      expect(requests.reads).toBe(2);
      expect(counter(root)).toBe('1');
      expect(FakeEventSource.created).toHaveLength(1);
    });

    it('stops following the requests once the shell is removed: no read of the open requests after a message of the feed', async () => {
      requests.open = [request('q1')];
      await mount('<nexus-shell current="servers"></nexus-shell>');
      const es = source();
      es.onopen!(new Event('open'));
      await settle();
      expect(requests.reads).toBe(1);

      document.body.innerHTML = '';
      es.emit(answered('q1'));
      await debounce();
      expect(requests.reads).toBe(1);
      expect(FakeEventSource.live.size).toBe(0);
    });

    it('opens a single EventSource, on both Mercure topics, on the page of the editor (Une connexion par page)', async () => {
      await mount('<nexus-shell current="editor" fill><main id="contenu" tabindex="-1"></main></nexus-shell>');
      expect(FakeEventSource.created.map((es) => es.url)).toEqual(['/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
    });

    it('holds one sources card in its sidebar', async () => {
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      expect(root.querySelectorAll('nexus-source-status')).toHaveLength(1);
      expect(root.querySelector('aside nexus-source-status')).not.toBeNull();
    });
  });

  describe('theme toggle', () => {
    const html = document.documentElement;
    const NAMES = ['Thème clair activé', 'Thème sombre activé'];

    /** The theme toggle of the top bar, found by its accessible name, whichever theme it names. */
    const themeToggle = (root: ShadowRoot): HTMLButtonElement => {
      const button = [...root.querySelectorAll('.topbar button')].find((b) =>
        NAMES.includes(b.getAttribute('aria-label') ?? b.textContent!.trim()),
      );
      expect(button).toBeDefined();
      return button as HTMLButtonElement;
    };

    const nameOf = (button: HTMLButtonElement): string => button.getAttribute('aria-label') ?? button.textContent!.trim();

    afterEach(() => {
      html.removeAttribute('data-theme');
      localStorage.clear();
      darkSystem = false;
    });

    it('goes from a light system to the dark theme: data-theme="dark" on <html>, pos-theme=dark stored, and the toggle named « Thème sombre activé » (Passage au thème sombre)', async () => {
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      expect(nameOf(themeToggle(root))).toBe('Thème clair activé');
      themeToggle(root).click();
      await settle();
      expect(html.getAttribute('data-theme')).toBe('dark');
      expect(localStorage.getItem('pos-theme')).toBe('dark');
      expect(nameOf(themeToggle(root))).toBe('Thème sombre activé');
    });

    it('names the toggle « Thème sombre activé » on a dark system without data-theme, and goes to the light theme on a press', async () => {
      darkSystem = true;
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      expect(nameOf(themeToggle(root))).toBe('Thème sombre activé');
      themeToggle(root).click();
      await settle();
      expect(html.getAttribute('data-theme')).toBe('light');
      expect(localStorage.getItem('pos-theme')).toBe('light');
      expect(nameOf(themeToggle(root))).toBe('Thème clair activé');
    });

    it('names the theme of data-theme on <html> before the theme of the system', async () => {
      darkSystem = true;
      html.setAttribute('data-theme', 'light');
      const root = await mount('<nexus-shell current="servers"></nexus-shell>');
      expect(nameOf(themeToggle(root))).toBe('Thème clair activé');
    });
  });

  it('can be defined twice without error, because two bundles share it', () => {
    expect(() => defineShell()).not.toThrow();
  });
});
