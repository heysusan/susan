import type { Observable } from 'rxjs';
import { durationMs, type Run } from '../domain/run';
import { type RunFilter, runFilter } from '../domain/run-classification';
import type { ShownRuns, View } from '../application/usecases';
import { BASE_STYLE, type Child, h, keyed, statusBadge } from './dom';
import { formatDuration, formatTime, questionHref, runHref, runStatus } from './labels';
import { problem } from './problem';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { services } from './services';

// A row that arrives in a live table appears; a row whose state changes flashes (design.md, motion).
const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`${BASE_STYLE}
tr[aria-selected="true"] td { background: var(--pos-accent-tint); }
@media (hover: hover) and (pointer: fine) { tbody tr[aria-selected="true"]:hover td { background: var(--pos-accent-tint); } }
tbody[data-live] > tr { transition: opacity 200ms var(--pos-ease-out), transform 200ms var(--pos-ease-out); }
@starting-style { tbody[data-live] > tr { opacity: 0; transform: translateY(4px); } }
tbody[data-live] > tr.flash { animation: pos-row-flash var(--pos-dur-flash) ease; }
@keyframes pos-row-flash { from { background-color: var(--pos-accent-tint); } }
@media (prefers-reduced-motion: reduce) {
  tbody[data-live] > tr { transition: none; }
  tbody[data-live] > tr.flash { animation: none; }
}
`);

/** Les puces de filtre par statut, dans l'ordre de l'en-tête ; `null` : « Tous ». */
const FILTERS: readonly { filter: RunFilter | null; label: string }[] = [
  { filter: null, label: 'Tous' },
  { filter: 'running', label: 'En cours' },
  { filter: 'request', label: 'À répondre' },
  { filter: 'failed', label: 'En échec' },
  { filter: 'done', label: 'Terminés' },
];

/** <nexus-run-list> : liste des runs en temps réel. Émet `run-selected` ({ runId }). */
export class RunListElement extends ReactiveElement<View<ShownRuns>> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private selected: string | null = null;
  private project = ''; // '' : tous les projets
  private filter: RunFilter | null = null;
  private view: View<ShownRuns> | null = null;

  private readonly chips = FILTERS.map(({ filter, label }) => {
    const chip = h('button', { class: 'pos-chip', type: 'button', 'aria-pressed': String(filter === null) }, label);
    chip.addEventListener('click', () => {
      this.filter = filter;
      this.draw();
    });
    return chip;
  });
  private readonly projectFilter = h('select', { 'data-id': 'project-filter', 'aria-label': 'Projet' }) as HTMLSelectElement;
  private readonly projectLabel = h('label', {}, 'Projet ', this.projectFilter);
  private readonly tools = h('div', { class: 'pos-card-tools' }, ...this.chips);
  private readonly stateSlot = h('div');
  private readonly headRow = h('tr');
  private readonly tbody = h('tbody');
  // à largeur de téléphone, le tableau défile dans son cadre : la page, elle, ne défile pas en largeur
  private readonly table = h(
    'div',
    { class: 'table-scroll' },
    h('table', {}, h('caption', {}, 'Runs, du plus récent au plus ancien'), h('thead', {}, this.headRow), this.tbody),
  );

  protected override mount(): void {
    this.projectFilter.addEventListener('change', () => {
      this.project = this.projectFilter.value;
      this.draw();
    });
    this.tbody.addEventListener('keydown', (e) => this.arrow(e));
    this.root.append(
      h('section', { class: 'pos-card panel' }, h('header', { class: 'pos-card-header' }, h('h2', {}, 'Runs'), this.tools), this.stateSlot),
    );
  }

  protected state$(): Observable<View<ShownRuns>> {
    return services().showRuns.execute();
  }

  protected render(view: View<ShownRuns>): void {
    this.view = view;
    if (view.kind === 'ready' && view.value.origin === 'read') {
      // une lecture (chargement, relecture après coupure) n'anime pas ses lignes : data-live revient à l'image suivante
      this.tbody.removeAttribute('data-live');
      requestAnimationFrame(() => this.tbody.setAttribute('data-live', ''));
    }
    this.draw();
  }

  /** Applique la vue courante, sans toucher à data-live : un filtre ou une sélection n'est pas une lecture. */
  private draw(): void {
    const view = this.view;
    if (view === null) {
      return;
    }
    if (view.kind !== 'ready' || view.value.runs.length === 0) {
      this.projectLabel.remove();
      this.stateSlot.replaceChildren(this.other(view));
      return;
    }
    const runs = view.value.runs;
    // La colonne n'apparaît que si une source connaît le projet d'au moins un run : sinon elle serait vide.
    const hasProjects = runs.some((r) => r.project !== null);
    const projects = [...new Set(runs.flatMap((r) => (r.project === null ? [] : [r.project])))].sort();
    // un projet qui a disparu de la liste ne doit pas laisser un filtre invisible
    const chosen = projects.includes(this.project) ? this.project : '';
    if (hasProjects) {
      this.projectFilter.replaceChildren(h('option', { value: '' }, 'Tous les projets'), ...projects.map((p) => h('option', { value: p }, p)));
      this.projectFilter.value = chosen;
      this.tools.append(this.projectLabel);
    } else {
      this.projectLabel.remove();
    }
    this.chips.forEach((chip, i) => chip.setAttribute('aria-pressed', String(FILTERS[i]!.filter === this.filter)));
    const shown = runs.filter((r) => (chosen === '' || r.project === chosen) && (this.filter === null || runFilter(r) === this.filter));
    this.headRow.replaceChildren(
      ...['Workflow', ...(hasProjects ? ['Projet'] : []), 'Statut', 'Début', 'Durée', 'Détail'].map((t) => h('th', { scope: 'col' }, t)),
    );
    const now = services().clock.now();
    keyed(this.tbody, shown, (run) => run.id, (run) => this.row(run.id), (node, run) => this.update(node as HTMLTableRowElement, run, hasProjects, now));
    if (this.stateSlot.firstChild !== this.table) {
      this.stateSlot.replaceChildren(this.table);
    }
  }

  private other(view: View<ShownRuns>): HTMLElement {
    if (view.kind === 'loading') {
      // squelette de la liste : même forme que le contenu à venir, annoncé une seule fois aux lecteurs d'écran
      const bar = (cls: string): HTMLElement => h('span', { class: `skeleton-bar ${cls}`, 'aria-hidden': 'true' });
      return h(
        'div',
        { role: 'status', 'aria-busy': 'true' },
        h('p', { class: 'sr-only' }, 'Chargement des runs…'),
        ...[0, 1, 2].map(() => h('div', { class: 'skeleton-row', 'aria-hidden': 'true' }, bar('w-name'), bar('w-pill'), bar('w-time'))),
      );
    }
    if (view.kind === 'failed') {
      return problem('La liste des runs', view.reason, () => this.restart());
    }
    return h(
      'div',
      { class: 'empty', role: 'status' },
      h('p', { class: 'empty-title' }, "Aucun run pour l'instant"),
      h('p', {}, 'Un run apparaît ici dès son démarrage. Lancez un workflow AWF, par exemple :'),
      h('code', {}, 'awf run mon-workflow'),
    );
  }

  /** La ligne d'un run : sa première cellule, et son bouton, restent les mêmes d'un rendu à l'autre pour garder le focus. */
  private row(id: string): HTMLTableRowElement {
    const button = h('button', { class: 'run', type: 'button' });
    button.addEventListener('click', (e) => {
      e.stopPropagation(); // la ligne écoute aussi le clic : une seule sélection
      this.select(id);
    });
    const tr = h('tr', {}, h('td', {}, button));
    tr.addEventListener('click', () => this.select(id)); // toute la ligne est cliquable ; le bouton reste la cible du clavier
    tr.addEventListener('animationend', () => tr.classList.remove('flash'));
    return tr;
  }

  private update(tr: HTMLTableRowElement, run: Run, hasProjects: boolean, now: Date): void {
    const status = runStatus(run);
    const previous = tr.dataset['status'];
    if (previous !== undefined && previous !== status.css && this.tbody.hasAttribute('data-live')) {
      tr.classList.add('flash');
    }
    tr.dataset['status'] = status.css;
    tr.setAttribute('aria-selected', String(run.id === this.selected));
    const first = tr.firstElementChild!;
    first.firstElementChild!.textContent = run.workflow;
    while (first.nextSibling !== null) {
      first.nextSibling.remove();
    }
    tr.append(
      ...(hasProjects ? [h('td', {}, run.project ?? '')] : []),
      h('td', {}, statusBadge(status), ...this.questionLink(run)),
      h('td', {}, formatTime(run.startedAt)),
      h('td', {}, formatDuration(durationMs(run, now))),
      h('td', {}, this.pageLink(run)),
    );
  }

  private select(id: string): void {
    this.selected = id;
    this.emit('run-selected', { runId: id });
    this.draw();
  }

  /** Les flèches haut et bas sélectionnent la ligne voisine et y portent le focus. */
  private arrow(e: KeyboardEvent): void {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') {
      return;
    }
    const from = (e.target as Element).closest('tr');
    const to = e.key === 'ArrowDown' ? from?.nextElementSibling : from?.previousElementSibling;
    const key = to?.getAttribute('data-key');
    if (to == null || key == null) {
      return;
    }
    e.preventDefault();
    this.select(key);
    to.querySelector<HTMLElement>('button.run')?.focus();
  }

  private pageLink(run: Run): HTMLElement {
    const link = h('a', { class: 'open-page', href: runHref(run.id), 'aria-label': `Page du run ${run.workflow}, démarré à ${formatTime(run.startedAt)}` }, 'Page du run');
    link.addEventListener('click', (e) => e.stopPropagation()); // le lien ouvre la page, il ne sélectionne pas la ligne
    return link;
  }

  private questionLink(run: Run): Child[] {
    if (run.request?.state !== 'open') {
      return [];
    }
    const link = h('a', { href: questionHref(run.request) }, 'Voir la question');
    link.addEventListener('click', (e) => e.stopPropagation()); // le lien ouvre la question, il ne sélectionne pas la ligne
    return [' ', link];
  }
}
