import { type CostsGateway, CostsReport } from '../application/costs';
import type { Clock } from '../application/ports';
import { HttpCostsGateway } from '../infrastructure/http-costs-gateway';
import { systemClock } from '../infrastructure/system-clock';

let gateway: CostsGateway | null = null;
let report: CostsReport | null = null;

/** Racine de composition des coûts : les tests y injectent un double de la passerelle et une horloge fixe. */
export function configureCosts(costs: CostsGateway, clock: Clock): void {
  gateway = costs;
  report = new CostsReport(costs, clock);
}

export function costsGateway(): CostsGateway {
  gateway ??= new HttpCostsGateway();
  return gateway;
}

export function costsReport(): CostsReport {
  report ??= new CostsReport(costsGateway(), systemClock);
  return report;
}
