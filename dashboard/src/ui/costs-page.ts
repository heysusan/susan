import type { Observable } from 'rxjs';
import type { View } from '../application/usecases';
import { type Cost, clusterLine, formatEuros, formatTokens, modelLine, type MonthCosts, totalLine } from '../domain/costs';
import { failedCosts, EMPTY_MONTH } from './costs-messages';
import { SHEET } from './costs-page-style';
import { costsReport } from './costs-services';
import { type Child, h } from './dom';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';

const TOP_CHANGES = 10;

const MONTH_NAME = new Intl.DateTimeFormat('fr-FR', { month: 'long', year: 'numeric', timeZone: 'UTC' });

/** « Novembre 2026 » pour `2026-11`. */
function monthTitle(month: string): string {
  const name = MONTH_NAME.format(new Date(`${month}-01T00:00:00Z`));
  return name.charAt(0).toUpperCase() + name.slice(1);
}

/** Le montant seul quand le cluster est tarifé ; sinon la ligne du domaine, qui dit pourquoi il n'y a pas de montant. */
function clusterCell(c: Cost): string {
  return c.cluster.status === 'priced' ? formatEuros(c.cluster.amountMicros) : clusterLine(c);
}

function table(caption: string, columns: readonly string[], rows: readonly (readonly Child[])[], className = ''): HTMLElement {
  return h(
    'table',
    className === '' ? {} : { class: className },
    h('caption', { class: 'sr-only' }, caption),
    h('thead', {}, h('tr', {}, ...columns.map((c) => h('th', { scope: 'col' }, c)))),
    h('tbody', {}, ...rows.map(([first = '', ...rest]) => h('tr', {}, h('th', { scope: 'row' }, first), ...rest.map((v) => h('td', {}, v))))),
  );
}

function section(title: string, body: HTMLElement, wide = false): HTMLElement {
  return h('section', wide ? { class: 'wide' } : {}, h('h3', {}, title), body);
}

/** <nexus-costs-page> : les coûts du mois courant, au total, par projet, par modèle et par change. */
export class CostsPageElement extends ReactiveElement<View<MonthCosts>> {
  static override sheets = [POSITRONIC_SHEET, SHEET];
  private readonly main = h('main');

  protected state$(): Observable<View<MonthCosts>> {
    return costsReport().state$();
  }

  override connectedCallback(): void {
    super.connectedCallback();
    void costsReport().load();
  }

  protected override mount(): void {
    this.root.append(this.main);
  }

  protected render(view: View<MonthCosts>): void {
    if (view.kind === 'loading') {
      this.main.replaceChildren(h('h2', {}, 'Coûts du mois'), h('p', { role: 'status', 'aria-busy': 'true' }, 'Chargement des coûts…'));
      return;
    }
    if (view.kind === 'failed') {
      this.main.replaceChildren(h('h2', {}, 'Coûts du mois'), h('div', { class: 'problem', role: 'alert' }, h('p', {}, failedCosts(view.reason))));
      return;
    }
    const m = view.value;
    const heading = h('h2', {}, monthTitle(m.month));
    if (m.total.runs === 0) {
      this.main.replaceChildren(heading, h('p', { class: 'empty', role: 'status' }, EMPTY_MONTH));
      return;
    }
    const c = m.total;
    this.main.replaceChildren(
      heading,
      h('dl', { class: 'total' }, h('dt', {}, 'Modèle'), h('dd', {}, modelLine(c)), h('dt', {}, 'Cluster'), h('dd', {}, clusterLine(c)), h('dt', {}, 'Total'), h('dd', {}, totalLine(c))),
      h(
        'div',
        { class: 'tables' },
        section(
          'Par projet',
          // The gauges of a project have their own column, wide enough for their figures: in the column of the name they
          // broke into one word per line.
          table(
            'Coûts par projet',
            ['Projet', 'Modèle', 'Cluster', 'Total', 'Jetons', 'Budget'],
            m.projects.map((p) => [p.project, formatEuros(p.cost.modelMicros), clusterCell(p.cost), formatEuros(p.cost.totalMicros), formatTokens(p.cost.tokens), h('nexus-budget-gauge' as 'div', { project: p.project })]),
            'projects',
          ),
          true,
        ),
        section(
          'Par modèle',
          table('Coûts par modèle', ['Modèle', 'Coût', 'Jetons'], m.models.map((l) => [l.label, l.amountMicros === null ? 'prix inconnu' : formatEuros(l.amountMicros), formatTokens(l.tokens)])),
        ),
        section(
          'Changes qui consomment le plus de jetons',
          table(
            'Les dix changes qui consomment le plus de jetons ce mois-ci',
            ['Change', 'Modèle', 'Cluster', 'Total', 'Jetons', 'Runs'],
            // Sorted on the tokens: with the subscription every amount reads 0 €, and the amounts no longer tell the changes apart.
            [...m.changes].sort((a, b) => b.cost.tokens - a.cost.tokens).slice(0, TOP_CHANGES).map((ch) => [ch.change, formatEuros(ch.cost.modelMicros), clusterCell(ch.cost), formatEuros(ch.cost.totalMicros), formatTokens(ch.cost.tokens), String(ch.cost.runs)]),
          ),
          true,
        ),
      ),
    );
  }
}
