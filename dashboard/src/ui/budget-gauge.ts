import { catchError, from, map, type Observable, of } from 'rxjs';
import type { BudgetList } from '../application/budget';
import { type CapGauge, type Gauge, gaugeOf } from '../domain/budget';
import { budgetBoard } from './budget-services';
import { h } from './dom';
import { BUDGET_STATE } from './labels';
import { ReactiveElement } from './reactive-element';

const UNIT: Record<CapGauge['unit'], string> = { euros: 'Budget en euros', tokens: 'Budget en jetons' };

const UNAVAILABLE: Gauge = {
  kind: 'error',
  code: 'budget_unavailable',
  title: 'Budget indisponible',
  hint: "Le tableau de bord ne joint pas l'API du budget : la dépense du projet n'est pas affichée. Rechargez la page dans une minute ; si le message reste, ouvrez la page Budget.",
};

export const budgetHref = (project: string): string => `/budget?project=${encodeURIComponent(project)}`;

function gaugeOfList(list: BudgetList, project: string): Gauge {
  if (list.kind === 'refused') {
    return { kind: 'error', code: list.code, title: list.title, hint: list.hint };
  }
  return gaugeOf(list.kind === 'listed' ? list.entries.find((e) => e.project === project) : undefined);
}

/** La jauge d'un plafond : un `meter` qui porte l'état, la part et la ligne du domaine. */
export function meter(cap: CapGauge): HTMLElement {
  const state = BUDGET_STATE[cap.state];
  return h(
    'div',
    {
      role: 'meter',
      'aria-valuemin': '0',
      'aria-valuemax': '100',
      'aria-valuenow': String(Math.min(cap.share, 100)),
      'aria-valuetext': cap.figure,
      'aria-label': UNIT[cap.unit],
      style: `--gauge-color: var(${cap.token})`,
    },
    h('span', { class: 'pill' }, `${state.glyph} ${state.label}`),
    ' ',
    cap.text,
  );
}

/** <nexus-budget-gauge project="…"> : la dépense du projet face à ses plafonds, avec le lien vers sa page Budget. */
export class BudgetGaugeElement extends ReactiveElement<Gauge> {
  private get project(): string {
    return this.getAttribute('project') ?? '';
  }

  protected state$(): Observable<Gauge> {
    const project = this.project;
    // A budget API that does not answer leaves the board usable: the gauge says so instead of staying empty.
    return from(budgetBoard().list()).pipe(
      map((list) => gaugeOfList(list, project)),
      catchError(() => of<Gauge>(UNAVAILABLE)),
    );
  }

  protected render(gauge: Gauge): void {
    const href = budgetHref(this.project);
    switch (gauge.kind) {
      case 'error':
        this.root.replaceChildren(h('p', { role: 'status' }, h('strong', {}, gauge.title), ' ', gauge.hint), h('a', { href }, 'Voir le budget'));
        return;
      case 'unset': {
        const state = BUDGET_STATE.unset;
        this.root.replaceChildren(h('p', {}, `${state.glyph} ${state.label}`), h('a', { href }, 'Fixer un plafond'));
        return;
      }
      case 'caps':
        this.root.replaceChildren(...gauge.caps.map(meter), h('a', { href }, 'Voir le budget'));
    }
  }
}
