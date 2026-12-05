import { from, type Observable } from 'rxjs';
import { type CostRead, readCost } from '../application/costs';
import { cardLine, clusterLine, modelLine, totalLine } from '../domain/costs';
import { costsGateway } from './costs-services';
import { h } from './dom';
import { ReactiveElement } from './reactive-element';

const UNAVAILABLE = 'Coût indisponible pour le moment. Rechargez la page pour le relire.';

/** <nexus-cost-detail run="…"> : les lignes Modèle, Cluster et Total d'un run. <nexus-cost-detail item="…"> : la ligne de carte d'un item, rien sans run. */
export class CostDetailElement extends ReactiveElement<CostRead> {
  protected state$(): Observable<CostRead> {
    const run = this.getAttribute('run');
    return from(readCost(costsGateway(), run !== null ? { run } : { item: this.getAttribute('item') ?? '' }));
  }

  protected render(read: CostRead): void {
    if (read.kind === 'failed') {
      this.root.replaceChildren(h('p', { role: 'status' }, UNAVAILABLE));
      return;
    }
    const c = read.cost;
    if (!this.hasAttribute('run')) {
      this.root.replaceChildren(...(c.runs === 0 ? [] : [h('p', {}, cardLine(c))]));
      return;
    }
    this.root.replaceChildren(
      h('dl', {}, h('dt', {}, 'Modèle'), h('dd', {}, modelLine(c)), h('dt', {}, 'Cluster'), h('dd', {}, clusterLine(c)), h('dt', {}, 'Total'), h('dd', {}, totalLine(c))),
    );
  }
}
