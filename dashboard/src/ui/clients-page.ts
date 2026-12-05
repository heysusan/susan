import { BehaviorSubject, combineLatest, map, type Observable } from 'rxjs';
import type { ClientsState, ClientsView } from '../application/clients';
import { type ClientPage, type ClientQuery, type ClientShow, type ClientsOverview, type ClientSummary, isClientShow, pageCount } from '../domain/clients';
import { EMPTY, emptySearch, failedFavorite, failedList, failedOverview } from './clients-messages';
import { SHEET } from './clients-page-style';
import { clientDirectory, clientsClock } from './clients-services';
import { h, keyed } from './dom';
import { formatRelative } from './labels';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';

interface PageView {
  readonly clients: ClientsState;
  readonly query: ClientQuery;
  readonly notice: string | null;
}

/** The delay after the last key of the search before the list is read again. */
const SEARCH_DELAY_MS = 300;

const FILTERS: readonly { show: ClientShow; label: string }[] = [
  { show: 'active', label: 'Actifs, 30 jours' },
  { show: 'favorites', label: 'Favoris' },
  { show: 'failed', label: '✕ Run en échec' },
  { show: 'all', label: 'Tous' },
];

const COLUMNS = ['Favori', 'Client', 'Dépôts', 'À traiter', 'Cartes ouvertes', 'Dernier run', 'Prochaine milestone', 'Activité'];

const KIND: Record<'user' | 'organization', string> = { organization: 'Organisation', user: 'Compte personnel' };

const svg = (paths: string): string =>
  `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">${paths}</svg>`;

const STAR = svg('<path d="M12 3l2.8 5.7 6.2.9-4.5 4.4 1.1 6.2L12 17.3 6.4 20.2l1.1-6.2L3 9.6l6.2-.9z"/>');

/** The four figure cards, in order; `scope` writes the line under the label. */
const STATS: readonly { label: string; icon: string; alert?: true; figure: (o: ClientsOverview) => number; scope?: (o: ClientsOverview) => string }[] = [
  { label: 'Clients actifs, 30 jours', icon: svg('<path d="M3 21h18M5 21V4h10v17M15 9h4v12M8 8h4M8 12h4M8 16h4"/>'), figure: (o) => o.active30d },
  { label: 'Cartes à traiter', icon: svg('<path d="M4 13h4l2 3h4l2-3h4M4 13l2-8h12l2 8v6H4z"/>'), figure: (o) => o.awaitingYou },
  {
    label: 'Runs en échec, 24 h',
    icon: svg('<circle cx="12" cy="12" r="9"/><path d="M9 9l6 6M15 9l-6 6"/>'),
    alert: true,
    figure: (o) => o.failedRuns24h,
    scope: (o) => (o.failedRuns24h > 0 ? `✕ chez ${o.failingClients} ${o.failingClients === 1 ? 'client' : 'clients'}` : ''),
  },
  { label: 'Milestones en retard', icon: svg('<path d="M5 21V4M5 4h11l-2 4 2 4H5"/>'), figure: (o) => o.lateMilestones },
];

const NUMBER = new Intl.NumberFormat('fr-FR');
const DUE = new Intl.DateTimeFormat('fr-FR', { day: 'numeric', month: 'short', timeZone: 'UTC' });

const plural = (n: number, one: string, many: string): string => `${NUMBER.format(n)} ${n === 1 ? one : many}`;

/** The query the address of the page names: a filter, a search and a page; anything else reads as the default. */
function queryOf(search: string): ClientQuery {
  const params = new URLSearchParams(search);
  const show = params.get('show');
  const page = Number(params.get('page'));
  return { show: isClientShow(show) ? show : 'active', q: params.get('q') ?? '', page: Number.isInteger(page) && page > 1 ? page : 1 };
}

function searchOf(query: ClientQuery): string {
  const params = new URLSearchParams({ show: query.show });
  if (query.q !== '') params.set('q', query.q);
  if (query.page > 1) params.set('page', String(query.page));
  return `?${params.toString()}`;
}

function button(label: string, onClick: () => void, attrs: Record<string, string> = {}): HTMLButtonElement {
  const el = h('button', { type: 'button', class: 'pos-button', ...attrs }, label);
  el.addEventListener('click', onClick);
  return el;
}

function icon(markup: string, attrs: Record<string, string> = {}): HTMLElement {
  const box = h('span', { class: 'pos-icon', ...attrs });
  box.innerHTML = markup; // constant SVG of this module, no external data
  return box;
}

/**
 * <nexus-clients-page>: the figures over every client, then a page of the clients for a filter and a search, with
 * their favorite mark. The filter, the search and the page live in the address (`?show=…&q=…&page=…`).
 */
export class ClientsPageElement extends ReactiveElement<PageView> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private readonly query$ = new BehaviorSubject<ClientQuery>({ show: 'active', q: '', page: 1 });
  private readonly notice$ = new BehaviorSubject<string | null>(null);
  private searchTimer: ReturnType<typeof setTimeout> | undefined;
  private shownState = '';
  private shownNotice: string | null = null;
  private shownProblem: string | null = null;

  private readonly summary = h('h2', { class: 'summary' }, 'Clients');
  private readonly stats = STATS.map((s) => ({
    spec: s,
    figure: h('p', { class: 'figure' }, '–'),
    scope: h('p', { class: 'scope' }),
    card: h('section', { class: 'pos-card pos-stat' }),
  }));
  private readonly statsProblem = h('div');
  private readonly noticeSlot = h('div');
  private readonly chips = FILTERS.map(({ show, label }) => {
    const chip = h('button', { type: 'button', class: 'pos-chip', 'aria-pressed': 'false' }, label);
    chip.addEventListener('click', () => this.change({ show, page: 1 }));
    return { show, chip };
  });
  private readonly searchInput = h('input', { type: 'search', id: 'client-search', autocomplete: 'off', spellcheck: 'false', placeholder: 'Rechercher un client' });
  private readonly stateSlot = h('div');
  private readonly tbody = h('tbody');
  private readonly table = h(
    'div',
    { class: 'table-scroll' },
    h(
      'table',
      {},
      h('caption', { class: 'sr-only' }, 'Clients, par ordre alphabétique'),
      h('thead', {}, h('tr', {}, ...COLUMNS.map((c) => h('th', { scope: 'col' }, c)))),
      this.tbody,
    ),
  );
  private readonly range = h('p', { class: 'label', 'aria-live': 'polite' });
  private readonly previous = button('Précédents', () => this.change({ page: this.query$.value.page - 1 }));
  private readonly next = button('Suivants', () => this.change({ page: this.query$.value.page + 1 }));
  private readonly pager = h('nav', { class: 'pager', 'aria-label': 'Pages des clients', hidden: '' }, this.range, h('div', { class: 'pager-buttons' }, this.previous, this.next));

  private get directory() {
    return clientDirectory();
  }

  protected state$(): Observable<PageView> {
    return combineLatest([this.directory.state$(), this.query$, this.notice$]).pipe(map(([clients, query, notice]) => ({ clients, query, notice })));
  }

  override connectedCallback(): void {
    super.connectedCallback();
    const query = queryOf(location.search);
    this.searchInput.value = query.q;
    this.query$.next(query);
    void this.directory.load(query);
    void this.directory.loadOverview();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    clearTimeout(this.searchTimer);
  }

  protected override mount(): void {
    for (const s of this.stats) {
      s.card.append(icon(s.spec.icon, { 'aria-hidden': 'true', ...(s.spec.alert ? { 'data-tone': 'alert' } : {}) }), h('div', {}, s.figure, h('p', { class: 'label' }, s.spec.label), s.scope));
    }
    this.searchInput.addEventListener('input', () => {
      clearTimeout(this.searchTimer);
      this.searchTimer = setTimeout(() => this.change({ q: this.searchInput.value.trim(), page: 1 }), SEARCH_DELAY_MS);
    });
    this.root.append(
      h(
        'div',
        { class: 'page' },
        this.summary,
        h('div', { class: 'stats' }, ...this.stats.map((s) => s.card)),
        this.statsProblem,
        this.noticeSlot,
        h(
          'section',
          { class: 'pos-card list', 'aria-labelledby': 'clients-title' },
          h(
            'header',
            { class: 'pos-card-header' },
            h('h2', { id: 'clients-title' }, 'Clients'),
            h(
              'div',
              { class: 'pos-card-tools' },
              h('div', { class: 'filters', role: 'group', 'aria-label': 'Filtrer les clients' }, ...this.chips.map((c) => c.chip)),
              h('div', { class: 'search' }, h('label', { class: 'sr-only', for: 'client-search' }, 'Rechercher un client par son nom'), this.searchInput),
            ),
          ),
          this.stateSlot,
          this.pager,
        ),
      ),
    );
  }

  protected render({ clients, query, notice }: PageView): void {
    for (const { show, chip } of this.chips) chip.setAttribute('aria-pressed', String(show === query.show));
    this.renderOverview(clients.overview);
    if (notice !== this.shownNotice) {
      this.shownNotice = notice;
      this.noticeSlot.replaceChildren(...(notice === null ? [] : [h('p', { class: 'notice', role: 'alert' }, notice)]));
    }
    this.renderList(clients.list, query);
  }

  // ── Figures ──────────────────────────────────────────────────────────────

  private renderOverview(overview: ClientsView<ClientsOverview>): void {
    const ready = overview.kind === 'ready' ? overview.value : null;
    this.summary.textContent = ready === null ? 'Clients' : `${plural(ready.clients, 'client', 'clients')}, ${plural(ready.repositories, 'dépôt', 'dépôts')}`;
    for (const s of this.stats) {
      s.figure.textContent = ready === null ? '–' : NUMBER.format(s.spec.figure(ready));
      s.scope.textContent = ready === null ? '' : (s.spec.scope?.(ready) ?? '');
      s.scope.hidden = s.scope.textContent === '';
      s.card.setAttribute('aria-busy', String(overview.kind === 'loading'));
    }
    const problem = overview.kind === 'failed' ? failedOverview(overview.reason) : null;
    if (problem !== this.shownProblem) {
      this.shownProblem = problem;
      this.statsProblem.replaceChildren(
        ...(problem === null ? [] : [h('div', { class: 'stats-problem', role: 'alert' }, h('p', {}, problem), button('Recalculer', () => void this.directory.loadOverview()))]),
      );
    }
  }

  // ── List ─────────────────────────────────────────────────────────────────

  private renderList(list: ClientsView<ClientPage>, query: ClientQuery): void {
    const page = list.kind === 'ready' ? list.value : null;
    this.pager.hidden = page === null || page.total === 0;
    if (page !== null && page.total > 0) {
      const first = (page.page - 1) * page.limit + 1;
      this.range.textContent = `Clients ${NUMBER.format(first)} à ${NUMBER.format(Math.min(page.total, page.page * page.limit))} sur ${NUMBER.format(page.total)}`;
      this.previous.disabled = page.page <= 1;
      this.next.disabled = page.page >= pageCount(page);
    }
    const shown = list.kind === 'failed' ? `failed:${list.reason}` : list.kind === 'loading' ? 'loading' : list.value.clients.length === 0 ? `empty:${query.show}:${query.q}` : 'table';
    if (shown !== this.shownState) {
      this.shownState = shown;
      this.stateSlot.replaceChildren(this.stateNode(list, query));
    }
    if (page !== null && page.clients.length > 0) {
      keyed(this.tbody, page.clients, (c) => c.name, () => this.row(), (node, c) => this.updateRow(node, c));
    }
  }

  private stateNode(list: ClientsView<ClientPage>, query: ClientQuery): HTMLElement {
    if (list.kind === 'loading') {
      const bar = (cls: string): HTMLElement => h('span', { class: `skeleton-bar ${cls}`, 'aria-hidden': 'true' });
      return h(
        'div',
        { role: 'status', 'aria-busy': 'true' },
        h('p', { class: 'sr-only' }, 'Chargement des clients…'),
        ...[0, 1, 2].map(() => h('div', { class: 'skeleton-row', 'aria-hidden': 'true' }, bar('w-name'), bar('w-num'), bar('w-num'), bar('w-text'))),
      );
    }
    if (list.kind === 'failed') {
      const m = failedList(list.reason);
      return h('div', { class: 'problem', role: 'alert' }, h('p', {}, h('strong', {}, m.what)), h('p', {}, m.detail), button('Réessayer', () => void this.directory.load(this.query$.value)));
    }
    if (list.value.clients.length === 0) {
      if (query.q !== '') {
        const m = emptySearch(query.q);
        return h('div', { class: 'empty', role: 'status' }, h('p', { class: 'empty-title' }, m.title), h('p', {}, m.hint), button('Effacer la recherche', () => this.clearSearch()));
      }
      const m = EMPTY[query.show];
      return h('div', { class: 'empty', role: 'status' }, h('p', { class: 'empty-title' }, m.title), h('p', {}, m.hint));
    }
    return this.table;
  }

  private row(): HTMLElement {
    const star = h('button', { type: 'button', class: 'star' });
    star.innerHTML = STAR; // constant SVG of this module
    star.addEventListener('click', () => void this.toggle(star.dataset['client'] ?? ''));
    return h(
      'tr',
      {},
      h('td', {}, star),
      h('th', { scope: 'row' }, h('a', { class: 'client' }), h('p', { class: 'kind' })),
      h('td', { class: 'num repositories' }),
      h('td', { class: 'num' }, h('span', { class: 'awaiting' })),
      h('td', { class: 'num open-cards' }),
      h('td', { class: 'last-run' }),
      h('td', {}, h('span', { class: 'milestone' })),
      h('td', { class: 'activity' }),
    );
  }

  private updateRow(tr: Element, c: ClientSummary): void {
    const star = tr.querySelector<HTMLButtonElement>('.star')!;
    star.dataset['client'] = c.name;
    star.setAttribute('aria-pressed', String(c.favorite));
    star.setAttribute('aria-label', c.favorite ? `Retirer ${c.name} des favoris` : `Ajouter ${c.name} aux favoris`);
    const link = tr.querySelector<HTMLAnchorElement>('.client')!;
    link.textContent = c.name;
    link.setAttribute('href', `client?owner=${encodeURIComponent(c.name)}`);
    const kind = tr.querySelector<HTMLElement>('.kind')!;
    kind.textContent = c.kind === null ? '' : KIND[c.kind];
    kind.hidden = c.kind === null;
    tr.querySelector('.repositories')!.textContent = NUMBER.format(c.repositories);
    const awaiting = tr.querySelector('.awaiting')!;
    awaiting.textContent = NUMBER.format(c.awaitingYou);
    awaiting.classList.toggle('some', c.awaitingYou > 0);
    tr.querySelector('.open-cards')!.textContent = NUMBER.format(c.openCards);
    tr.querySelector('.last-run')!.replaceChildren(
      c.failedRuns24h > 0
        ? h('span', { class: 'pos-status status-failed' }, `✕ ${NUMBER.format(c.failedRuns24h)} en échec, 24 h`)
        : h('span', { class: 'muted' }, 'Aucun échec, 24 h'),
    );
    const milestone = tr.querySelector('.milestone')!;
    const m = c.nextMilestone;
    milestone.textContent = m === null ? 'Aucune' : `${m.title} · ${DUE.format(m.dueOn)}${m.late ? ' · en retard' : ''}`;
    milestone.classList.toggle('late', m?.late === true);
    milestone.classList.toggle('muted', m === null);
    const activity = tr.querySelector('.activity')!;
    activity.textContent = c.lastActivity === null ? 'Aucune' : formatRelative(c.lastActivity, clientsClock().now());
    activity.classList.toggle('muted', c.lastActivity === null);
  }

  // ── Actions ──────────────────────────────────────────────────────────────

  /** Moves to another filter, search or page: writes it in the address, then reads the list again. */
  private change(part: Partial<ClientQuery>): void {
    const query = { ...this.query$.value, ...part };
    history.replaceState(history.state, '', searchOf(query));
    this.query$.next(query);
    void this.directory.load(query);
  }

  private clearSearch(): void {
    clearTimeout(this.searchTimer);
    this.searchInput.value = '';
    this.change({ q: '', page: 1 });
    this.searchInput.focus();
  }

  private async toggle(name: string): Promise<void> {
    const outcome = await this.directory.toggleFavorite(name);
    if (outcome === null) {
      return;
    }
    this.notice$.next(outcome.kind === 'failed' ? failedFavorite(name, outcome.favorite, outcome.reason) : null);
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'nexus-clients-page': ClientsPageElement;
  }
}
