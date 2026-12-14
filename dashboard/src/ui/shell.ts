import { combineLatest, defer, filter, finalize, map, Observable, pairwise } from 'rxjs';
import { saveSidebar, saveTheme } from '../infrastructure/local-storage-preferences';
import { h } from './dom';
import { BACKLOG_ICON, BOARD_ICON, CLIENTS_ICON, COSTS_ICON, DASHBOARD_ICON, EDITOR_ICON, REQUESTS_ICON, SERVERS_ICON } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { requestsBoard, requestsFeed } from './requests-services';
import type { SourceStatusElement } from './source-status';
import { realtime } from './services';
import type { Edition } from './theme';

/** The pages of the application, in the order of the navigation. `href` is relative: it holds from `/`, `/editor`, `/requests`, `/backlog`, `/board`, `/clients`, `/costs` and `/servers`. `icon`, mandatory, is a constant SVG set in a `pos-icon` box. */
export const PAGES = [
  { id: 'dashboard', label: 'Tableau de bord', title: 'Tableau de bord', href: './', icon: DASHBOARD_ICON },
  { id: 'editor', label: 'Éditeur', title: 'Éditeur de workflows', href: 'editor', icon: EDITOR_ICON },
  { id: 'requests', label: 'À traiter', title: 'À traiter par vous', href: 'requests', icon: REQUESTS_ICON },
  { id: 'backlog', label: 'Backlog', title: 'Backlog', href: 'backlog', icon: BACKLOG_ICON },
  { id: 'board', label: 'Tableau', title: 'Tableau', href: 'board', icon: BOARD_ICON },
  { id: 'clients', label: 'Clients', title: 'Clients', href: 'clients', icon: CLIENTS_ICON },
  { id: 'costs', label: 'Coûts', title: 'Coûts', href: 'costs', icon: COSTS_ICON },
  { id: 'servers', label: 'Serveurs', title: 'Serveurs AWF', href: 'servers', icon: SERVERS_ICON },
] as const satisfies readonly { id: string; label: string; title: string; href: string; icon: string }[];

export type PageId = (typeof PAGES)[number]['id'];

/** Lit l'édition que le serveur pose sur `<html data-edition>`, de façon synchrone ; toute autre valeur vaut Solo. */
const editionOf = (doc: Document): Edition => (doc.documentElement.getAttribute('data-edition') === 'nexus' ? 'nexus' : 'solo');

const PRODUCT: Record<Edition, string> = { solo: 'Solo Dashboard', nexus: 'Nexus Dashboard' };

/** The first segment of the breadcrumb: the edition of the page, « Susan » when the server wrote none. */
const crumbRootOf = (doc: Document): string => {
  if (!doc.documentElement.hasAttribute('data-edition')) return 'Susan';
  return editionOf(doc) === 'nexus' ? 'Nexus' : 'Solo';
};

/** Logo « cerveau-circuit » : moitié gauche organique, moitié droite en pistes terminées par des nœuds. Constante, sans donnée externe. */
const LOGO = `<svg class="logo" viewBox="0 0 32 32" aria-hidden="true" focusable="false">
<path d="M16 7C13 4.5 7.5 5 6.5 10C3.5 11.5 3.5 17 6 18.5C5.5 22.5 10 25.5 13.5 23.5C14.5 24.5 15.5 24.5 16 24ZM6 18.5C9 18 11 16 11 13M16 7V24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>
<path d="M16 9H21V6M16 15H26M16 21H21V26" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>
<g class="accent"><circle cx="21" cy="6" r="2"/><circle cx="26" cy="15" r="2"/><circle cx="21" cy="26" r="2"/></g></svg>`;

const logo = (): Node => {
  const template = document.createElement('template');
  template.innerHTML = LOGO;
  return template.content.firstElementChild!;
};

/** Widest window, in px, where the sidebar becomes a drawer. A custom property cannot be used in a media query. */
export const DRAWER_MAX_WIDTH = 959;

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`
:host { display: grid; grid-template-columns: auto minmax(0, 1fr); min-height: 100vh; border-top: 3px solid var(--pos-accent);
        background: var(--pos-paper); color: var(--pos-ink); font: 400 var(--pos-fs-body)/1.5 var(--pos-font); }
:host([fill]) { height: 100%; min-height: 0; }
* { box-sizing: border-box; }
aside { position: relative; display: flex; flex-direction: column; gap: var(--pos-s6); width: var(--pos-sidebar, 240px); padding: var(--pos-s4);
        border-right: 1px solid var(--pos-line); }
:host([data-rail]) aside { width: var(--pos-rail, 72px); }
:host([data-animating]) aside { transition: width 200ms cubic-bezier(0.23, 1, 0.32, 1); }
:host([data-rail]) .words, :host([data-rail]) nav .label, :host([data-rail]) .collapse .label { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); white-space: nowrap; }
.collapse { display: flex; align-items: center; gap: var(--pos-s3); min-height: 36px; padding: 0 var(--pos-s3); border: 0; border-radius: var(--pos-radius-control);
            background: none; color: var(--pos-muted); font: inherit; font-weight: 500; white-space: nowrap; cursor: pointer; }
.icon { display: inline-flex; }
nav .pos-icon { width: var(--pos-icon-box-nav); height: var(--pos-icon-box-nav); margin-right: var(--pos-s2); }
nav .pos-icon svg { width: 16px; height: 16px; }
:host([data-rail]) nav .pos-icon { margin-right: 0; }
.collapse svg { width: 16px; height: 16px; flex: none; }
:host([data-rail]) .collapse svg { transform: rotate(180deg); }
.collapse kbd { font: 400 11px var(--pos-mono); }
.collapse:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.tooltip { position: absolute; left: calc(100% + var(--pos-s2)); z-index: var(--pos-z-tooltip); padding: var(--pos-s1) var(--pos-s2); border-radius: var(--pos-radius-control);
           background: var(--pos-ink); color: var(--pos-paper); font-size: var(--pos-fs-sm); white-space: nowrap; pointer-events: none;
           transform-origin: left center; animation: tooltip-in 125ms cubic-bezier(0.23, 1, 0.32, 1); }
.tooltip[hidden] { display: none; }
@keyframes tooltip-in { from { opacity: 0; transform: scale(0.97); } }
.brand { display: inline-flex; align-items: center; gap: var(--pos-s2); color: var(--pos-ink); text-decoration: none;
         transition: transform var(--pos-dur-press) cubic-bezier(0.23, 1, 0.32, 1); }
.brand:active { transform: scale(0.97); }
.logo { width: 28px; height: 28px; flex: none; }
.logo .accent { fill: var(--pos-accent); }
.words { display: flex; flex-direction: column; line-height: 1.2; }
.name { font-family: var(--pos-font); font-weight: 600; font-size: 20px; }
.dot { color: var(--pos-accent); }
.product { font-size: 12px; font-weight: 500; color: var(--pos-muted); }
nav ul, nav ol { display: flex; margin: 0; padding: 0; list-style: none; }
nav ul { flex-direction: column; gap: var(--pos-s1); }
nav a { display: flex; align-items: center; min-height: 36px; padding: 0 var(--pos-s3); border-radius: var(--pos-radius-control);
        color: var(--pos-muted); font-weight: 500; text-decoration: none; transition: background-color 120ms ease, color 120ms ease; }
nav a[aria-current="page"] { color: var(--pos-accent-strong); background: var(--pos-accent-tint); }
a:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
@media (hover: hover) and (pointer: fine) { nav a:not([aria-current]):hover { color: var(--pos-ink); } }
.column { display: flex; flex-direction: column; min-width: 0; min-height: 0; }
.topbar { position: sticky; top: 0; z-index: var(--pos-z-topbar); display: flex; align-items: center; justify-content: space-between; gap: var(--pos-s3);
          padding: var(--pos-s3) var(--pos-s6); border-bottom: 1px solid var(--pos-line); }
.lead { display: flex; align-items: center; min-width: 0; }
:host([data-scrolled]) .topbar { backdrop-filter: blur(12px); }
.crumbs ol { gap: var(--pos-s2); color: var(--pos-muted); font-size: var(--pos-fs-sm); }
.crumbs li + li::before { content: "/"; margin-right: var(--pos-s2); }
.topbar h1 { margin: 0; font-size: var(--pos-fs-lg); font-weight: 600; }
.topbar h1.subject { font-family: var(--pos-mono); overflow-wrap: anywhere; }
.crumbs a { display: inline; min-height: 0; padding: 0; color: inherit; font-weight: inherit; text-decoration: underline; text-underline-offset: 2px; }
::slotted(main) { flex: 1; min-height: 0; }
.menu { min-width: 40px; min-height: 40px; margin-right: var(--pos-s3); padding: 0; border: 1px solid var(--pos-line); border-radius: var(--pos-radius-control);
        background: none; color: var(--pos-ink); cursor: pointer; vertical-align: middle; }
.menu svg { width: 18px; height: 18px; }
.theme { display: inline-flex; align-items: center; justify-content: center; flex: none; min-width: 36px; min-height: 36px; padding: 0; border: 1px solid var(--pos-line); border-radius: var(--pos-radius-control);
         background: none; color: var(--pos-ink); font: inherit; cursor: pointer; }
.theme svg { width: 18px; height: 18px; }
.theme:focus-visible, .menu:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
.scrim { display: none; }
@media (max-width: ${DRAWER_MAX_WIDTH}px) {
  :host { grid-template-columns: minmax(0, 1fr); }
  .collapse { display: none; }
  aside { position: fixed; z-index: var(--pos-z-nav-drawer); top: var(--pos-s3); bottom: var(--pos-s3); left: var(--pos-s3); width: var(--pos-sidebar, 240px);
          border: 1px solid var(--pos-line); border-radius: var(--pos-radius-card, 20px); background: var(--pos-paper); box-shadow: 0 12px 32px rgb(0 0 0 / 0.18);
          visibility: hidden; transform: translateX(calc(-100% - 24px));
          transition: transform var(--pos-dur-drawer-out) var(--pos-ease-drawer, cubic-bezier(0.32, 0.72, 0, 1)), visibility 0s var(--pos-dur-drawer-out); }
  :host([data-drawer]) aside { visibility: visible; transform: none; transition: transform var(--pos-dur-drawer-in) var(--pos-ease-drawer, cubic-bezier(0.32, 0.72, 0, 1)); }
  .scrim { display: block; position: fixed; z-index: var(--pos-z-nav-scrim); inset: 0; background: rgb(0 0 0 / 0.32); opacity: 0; pointer-events: none; transition: opacity var(--pos-dur-drawer-out) ease; }
  :host([data-drawer]) .scrim { opacity: 1; pointer-events: auto; transition-duration: var(--pos-dur-drawer-in); }
}
@media (prefers-reduced-motion: reduce) { nav a, .brand, aside, :host([data-drawer]) aside, .scrim { transition: none; } .tooltip { animation: none; } }
`);

/** Menu icon: three lines. Constant, without external data. */
const CHEVRON_ICON = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true" focusable="false"><path d="M15 6l-6 6 6 6"/></svg>`;
const THEME_ICON = `<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><circle cx="12" cy="12" r="8" fill="none" stroke="currentColor" stroke-width="2"/><path d="M12 4a8 8 0 0 1 0 16z" fill="currentColor"/></svg>`;

/** A span holding a fixed inline SVG icon. */
function svgIcon(svg: string): HTMLElement {
  const span = h('span', { class: 'icon' });
  span.innerHTML = svg;
  return span;
}

/** The icon of a navigation entry, in a tinted box; the label next to it names the link. */
function navIcon(svg: string): HTMLElement {
  const box = h('span', { class: 'pos-icon', 'aria-hidden': 'true' });
  box.innerHTML = svg;
  return box;
}

const MENU_ICON = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true" focusable="false"><path d="M4 7h16M4 12h16M4 17h16"/></svg>`;

/** An element of the rail and the text its tooltip shows. */
type RailTarget = { element: HTMLElement; text: string };

/** Delay before the first tooltip of the rail. */
const TOOLTIP_DELAY = 400;

const SIDEBAR_ID = 'sidebar';

/** True when the key comes from a field where `[` is a character to type. */
const typedInField = (event: KeyboardEvent): boolean => {
  const origin = event.composedPath()[0];
  return origin instanceof HTMLElement && (['INPUT', 'TEXTAREA', 'SELECT'].includes(origin.tagName) || origin.isContentEditable);
};

/** `[` alone, or with exactly Ctrl and Alt (AltGr on some layouts). */
const isSidebarKey = (event: KeyboardEvent): boolean =>
  event.key === '[' && !event.metaKey && !event.shiftKey && event.ctrlKey === event.altKey;

interface ShellAttributes {
  current: string | null;
  crumb: string | null;
  subject: string | null;
}

type Theme = 'light' | 'dark';

const THEME_NAME: Record<Theme, string> = { light: 'Thème clair activé', dark: 'Thème sombre activé' };

interface ShellState extends ShellAttributes {
  /** The displayed theme: `data-theme` of `<html>`, or the theme of the system without it. */
  theme: Theme;
  /** Open requests, or null while the list is not loaded or the realtime connection is not connected: a frozen number can be wrong. */
  open: number | null;
}

const REQUESTS_INDEX = PAGES.findIndex((p) => p.id === 'requests');

/**
 * <nexus-shell current="dashboard|editor|requests|backlog|board|clients|costs|servers" crumb="…"> : la structure commune des pages, c'est-à-dire la barre
 * latérale (logo, navigation), la barre du haut (fil d'Ariane, titre) et la zone de contenu.
 *
 * Le contenu par défaut est le corps de la page (un `<main>` y prend la hauteur restante). Sur le tableau de bord, `crumb` désigne un run :
 * le fil d'Ariane et le titre finissent par « Run » suivi de sa valeur. Sur toute autre page, ils finissent par `crumb` tel quel.
 *
 * `subject` names what a page of the section shows, such as a client: the segment of the section links to its page, and the
 * trail and the heading end with the subject, in mono.
 *
 * Attribut `fill` : le shell prend la hauteur de son parent au lieu de celle de la fenêtre, pour une page qui défile par zones.
 */
export class AppShellElement extends ReactiveElement<ShellState> {
  static override sheets = [POSITRONIC_SHEET, SHEET];

  private links: HTMLAnchorElement[] = [];
  private crumbs!: HTMLOListElement;
  private heading!: HTMLHeadingElement;
  private product = '';
  private crumbRoot = 'Susan';
  private sidebar!: HTMLElement;
  private collapse!: HTMLButtonElement;
  private tooltip!: HTMLElement;
  private sources!: SourceStatusElement;
  private tooltipTimer: ReturnType<typeof setTimeout> | undefined;
  /** A tooltip has shown since the pointer or the focus entered the sidebar: the next one shows without delay. */
  private warm = false;
  private pointerInside = false;
  private focusInside = false;
  /** Matches while the window is narrow enough for the drawer. */
  private narrow!: MediaQueryList;
  private menu!: HTMLButtonElement;
  private column!: HTMLElement;
  private scrim!: HTMLElement;
  private count!: HTMLElement;
  private themeToggle!: HTMLButtonElement;

  private readonly onScroll = (): void => {
    this.toggleAttribute('data-scrolled', window.scrollY > 0);
  };

  private readonly onKeydown = (event: KeyboardEvent): void => {
    if (!isSidebarKey(event) || typedInField(event) || this.narrow.matches) return;
    event.preventDefault();
    this.setRail(!this.isRail(), false);
  };

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener('scroll', this.onScroll, { passive: true });
    this.ownerDocument.addEventListener('keydown', this.onKeydown);
    this.narrow.addEventListener('change', this.onNarrowChange);
    this.reflectNarrow();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('scroll', this.onScroll);
    this.ownerDocument.removeEventListener('keydown', this.onKeydown);
    this.narrow.removeEventListener('change', this.onNarrowChange);
    this.closeDrawer(false);
    this.hideTooltip();
  }

  /** `data-sidebar` on `<html>` is the only source of the state. */
  private isRail(): boolean {
    return this.ownerDocument.documentElement.getAttribute('data-sidebar') === 'rail';
  }

  private reflectRail(): void {
    const rail = this.isRail() && !this.narrow.matches;
    this.toggleAttribute('data-rail', rail);
    this.sources.toggleAttribute('compact', rail);
    this.collapse.setAttribute('aria-expanded', String(!rail));
    if (!rail) this.hideTooltip();
  }

  /** Sets the attribute on `<html>` before saving, so that it stays the source of the state. */
  private setRail(rail: boolean, animate: boolean): void {
    const html = this.ownerDocument.documentElement;
    if (rail) html.setAttribute('data-sidebar', 'rail');
    else html.removeAttribute('data-sidebar');
    saveSidebar(rail ? 'rail' : 'expanded');
    this.toggleAttribute('data-animating', animate && !window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    this.reflectRail();
  }

  private readonly onNarrowChange = (): void => {
    if (!this.narrow.matches) this.closeDrawer(false);
    this.reflectNarrow();
  };

  /** The rail choice does not apply to the drawer, and the menu button only shows in drawer mode. */
  private reflectNarrow(): void {
    this.menu.hidden = !this.narrow.matches;
    this.reflectRail();
  }

  private isDrawerOpen(): boolean {
    return this.hasAttribute('data-drawer');
  }

  private openDrawer(): void {
    this.setAttribute('data-drawer', '');
    this.menu.setAttribute('aria-expanded', 'true');
    this.column.setAttribute('inert', '');
    this.links[0]!.focus();
  }

  private closeDrawer(restoreFocus: boolean): void {
    if (!this.isDrawerOpen()) return;
    this.removeAttribute('data-drawer');
    this.menu.setAttribute('aria-expanded', 'false');
    this.column.removeAttribute('inert');
    if (restoreFocus) this.menu.focus();
  }

  /** Escape closes the open drawer; Tab and Shift+Tab loop over its entries. */
  private displayedTheme(): Theme {
    const attribute = this.ownerDocument.documentElement.getAttribute('data-theme');
    if (attribute === 'light' || attribute === 'dark') return attribute;
    return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }

  /** Sets the attribute on `<html>` before saving; `theme$()` sees the change and renders it. */
  private toggleTheme(): void {
    const theme: Theme = this.displayedTheme() === 'dark' ? 'light' : 'dark';
    this.ownerDocument.documentElement.setAttribute('data-theme', theme);
    saveTheme(theme);
  }

  private theme$(): Observable<Theme> {
    return new Observable<Theme>((subscriber) => {
      const read = (): void => subscriber.next(this.displayedTheme());
      const observer = new MutationObserver(read);
      observer.observe(this.ownerDocument.documentElement, { attributeFilter: ['data-theme'] });
      const system = window.matchMedia('(prefers-color-scheme: dark)');
      system.addEventListener('change', read);
      read();
      return () => {
        observer.disconnect();
        system.removeEventListener('change', read);
      };
    });
  }

  private onDrawerKeydown(event: KeyboardEvent): void {
    if (!this.isDrawerOpen()) return;
    if (event.key === 'Escape') {
      this.closeDrawer(true);
      return;
    }
    if (event.key !== 'Tab') return;
    const first = this.links[0]!;
    const last = this.links[this.links.length - 1]!;
    const target = event.shiftKey ? (event.target === first ? last : null) : event.target === last ? first : null;
    if (target === null) return;
    event.preventDefault();
    target.focus();
  }

  private showTooltip({ element, text }: RailTarget): void {
    clearTimeout(this.tooltipTimer);
    const show = (): void => {
      this.warm = true;
      this.tooltip.textContent = text;
      this.tooltip.style.top = `${element.offsetTop}px`;
      this.tooltip.hidden = false;
    };
    if (this.warm) show();
    else this.tooltipTimer = setTimeout(show, TOOLTIP_DELAY);
  }

  private hideTooltip(): void {
    clearTimeout(this.tooltipTimer);
    this.tooltip.hidden = true;
  }

  /** The delay comes back once the pointer has left the rail and the focus has left the sidebar. */
  private coolDown(): void {
    if (!this.pointerInside && !this.focusInside) this.warm = false;
  }

  /** An entry of the rail that the tooltip names: a link of the navigation, or the compact sources card. */
  private railTarget(target: EventTarget | null): RailTarget | null {
    if (target === this.sources) return { element: this.sources, text: this.sources.summary };
    const link = this.links.find((a) => a === target);
    return link === undefined ? null : { element: link, text: link.querySelector('.label')!.textContent ?? '' };
  }

  private listenToSidebar(): void {
    this.collapse.addEventListener('click', (event) => this.setRail(!this.isRail(), event.detail > 0));
    this.menu.addEventListener('click', () => (this.isDrawerOpen() ? this.closeDrawer(true) : this.openDrawer()));
    this.scrim.addEventListener('click', () => this.closeDrawer(true));
    this.sidebar.addEventListener('keydown', (event) => this.onDrawerKeydown(event));
    this.sidebar.addEventListener('transitionend', (event) => {
      if (event.target !== this.sidebar) return;
      this.removeAttribute('data-animating');
      this.emit('shell-resized', null);
    });
    this.sidebar.addEventListener('focusin', (event) => {
      this.focusInside = true;
      const target = this.railTarget(event.target);
      if (target !== null && this.isRail()) this.showTooltip(target);
    });
    this.sidebar.addEventListener('focusout', (event) => {
      this.hideTooltip();
      if (!(event.relatedTarget instanceof Node && this.sidebar.contains(event.relatedTarget))) {
        this.focusInside = false;
        this.coolDown();
      }
    });
    this.sidebar.addEventListener('pointerover', (event) => {
      this.pointerInside = true;
      const target = this.railTarget(event.target);
      if (target !== null && this.isRail()) this.showTooltip(target);
    });
    this.sidebar.addEventListener('pointerout', (event) => {
      if (this.railTarget(event.target) !== null) this.hideTooltip();
    });
    this.sidebar.addEventListener('pointerleave', () => {
      this.pointerInside = false;
      this.coolDown();
    });
  }

  protected override mount(): void {
    this.product = PRODUCT[editionOf(this.ownerDocument)];
    this.crumbRoot = crumbRootOf(this.ownerDocument);
    this.narrow = window.matchMedia(`(max-width: ${DRAWER_MAX_WIDTH}px)`);
    this.menu = h('button', { type: 'button', class: 'menu', 'aria-label': 'Menu', 'aria-controls': SIDEBAR_ID, 'aria-expanded': 'false' });
    this.menu.innerHTML = MENU_ICON;
    this.scrim = h('div', { class: 'scrim' });
    this.links = PAGES.map((p) => h('a', { href: p.href }, navIcon(p.icon), h('span', { class: 'label' }, p.label)));
    this.count = h('span', { class: 'count', hidden: '' });
    this.links[REQUESTS_INDEX]!.append(this.count);
    this.crumbs = h('ol', {});
    this.heading = h('h1', {});
    this.collapse = h(
      'button',
      { type: 'button', class: 'collapse', 'aria-label': 'Replier la barre latérale', 'aria-controls': SIDEBAR_ID },
      svgIcon(CHEVRON_ICON),
      h('span', { class: 'label', 'aria-hidden': 'true' }, 'Replier ', h('kbd', {}, '[')),
    );
    this.tooltip = h('div', { class: 'tooltip', role: 'tooltip', hidden: '' });
    this.sources = document.createElement('nexus-source-status') as SourceStatusElement;
    this.themeToggle = h('button', { type: 'button', class: 'theme' });
    this.themeToggle.innerHTML = THEME_ICON;
    this.themeToggle.addEventListener('click', () => this.toggleTheme());
    this.sidebar = h(
      'aside',
      { id: SIDEBAR_ID },
        h(
          'a',
          { class: 'brand', href: './', 'aria-label': `Hey Susan ${this.product}` },
          logo(),
          h('span', { class: 'words' }, h('span', { class: 'name' }, 'Hey Susan', h('span', { class: 'dot' }, '.')), h('span', { class: 'product' }, this.product)),
        ),
        h('nav', { 'aria-label': 'Navigation principale' }, h('ul', {}, ...this.links.map((a) => h('li', {}, a)))),
        this.sources,
        this.collapse,
        this.tooltip,
    );
    this.column = h(
      'div',
      { class: 'column' },
      h('header', { class: 'topbar' }, h('div', { class: 'lead' }, this.menu, h('div', {}, h('nav', { class: 'crumbs', 'aria-label': "Fil d'Ariane" }, this.crumbs), this.heading)), this.themeToggle),
      h('slot', {}),
    );
    this.root.append(this.sidebar, this.scrim, this.column);
    this.reflectNarrow();
    this.listenToSidebar();
  }

  private attributes$(): Observable<ShellAttributes> {
    return new Observable<ShellAttributes>((subscriber) => {
      const read = (): void =>
        subscriber.next({ current: this.getAttribute('current'), crumb: this.getAttribute('crumb'), subject: this.getAttribute('subject') });
      const observer = new MutationObserver(read);
      observer.observe(this, { attributeFilter: ['current', 'crumb', 'subject'] });
      read();
      return () => observer.disconnect();
    });
  }

  /** The shell reads the open requests on every page, follows the feed, and reads them again when the connection comes back. */
  protected state$(): Observable<ShellState> {
    return defer(() => {
      const board = requestsBoard();
      void board.refresh();
      const following = board.follow(requestsFeed());
      const rereading = realtime()
        .connection()
        .pipe(
          pairwise(),
          filter(([before, now]) => before === 'reconnecting' && now === 'connected'),
        )
        .subscribe(() => void board.refresh());
      return combineLatest([this.attributes$(), board.state$(), realtime().connection(), this.theme$()]).pipe(
        map(([attributes, view, connection, theme]) => ({
          ...attributes,
          open: view.kind === 'ready' && connection === 'connected' ? view.value.length : null,
          theme,
        })),
        finalize(() => {
          following.unsubscribe();
          rereading.unsubscribe();
        }),
      );
    });
  }

  protected render({ current, crumb, subject, open, theme }: ShellState): void {
    this.themeToggle.setAttribute('aria-label', THEME_NAME[theme]);
    this.count.hidden = open === null;
    this.count.textContent = open === null ? '' : String(open);
    const requests = this.links[REQUESTS_INDEX]!;
    if (open === null) requests.removeAttribute('aria-label');
    else requests.setAttribute('aria-label', `${PAGES[REQUESTS_INDEX]!.label}, ${open} ${open === 1 ? 'demande' : 'demandes'}`);
    PAGES.forEach((p, i) => {
      if (p.id === current) this.links[i]!.setAttribute('aria-current', 'page');
      else this.links[i]!.removeAttribute('aria-current');
    });
    const page = PAGES.find((p) => p.id === current);
    const named = subject !== null && subject !== '';
    const trail: { text: string; href?: string }[] = [
      { text: this.crumbRoot },
      ...(page ? [named ? { text: page.title, href: page.href } : { text: page.title }] : []),
      ...(crumb !== null ? [{ text: current === 'dashboard' ? `Run ${crumb}` : crumb }] : []),
      ...(named ? [{ text: subject }] : []),
    ];
    // the counter renders too: the trail nodes stay in place while their text and links do not change
    const signature = (items: readonly { text: string; href?: string | undefined }[]): string => items.map((t) => `${t.text}>${t.href ?? ''}`).join('/');
    const shown = [...this.crumbs.children].map((li) => ({ text: li.textContent ?? '', href: li.querySelector('a')?.getAttribute('href') ?? undefined }));
    if (signature(trail) !== signature(shown)) {
      this.crumbs.replaceChildren(...trail.map((t) => h('li', {}, t.href === undefined ? t.text : h('a', { href: t.href }, t.text))));
    }
    this.heading.textContent = trail.length > 1 ? trail[trail.length - 1]!.text : `Susan ${this.product}`;
    this.heading.classList.toggle('subject', named);
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'nexus-shell': AppShellElement;
  }
}

/** Enregistre l'élément une seule fois : le tableau de bord et l'éditeur sont deux bundles qui le partagent. */
export function defineShell(): void {
  if (customElements.get('nexus-shell') === undefined) {
    customElements.define('nexus-shell', AppShellElement);
  }
}
