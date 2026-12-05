import { BehaviorSubject, firstValueFrom, type Observable } from 'rxjs';
import { type Cost, currentMonth, type MonthCosts } from '../domain/costs';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { Clock } from './ports';
import type { View } from './usecases';

/** Lecture des coûts. Chaque flux émet une fois puis se termine, ou lève une erreur de `errors.ts`. */
export interface CostsGateway {
  run(id: string): Observable<Cost>;
  item(id: string): Observable<Cost>;
  month(month: string): Observable<MonthCosts>;
}

export type CostsFailure = 'unreachable' | 'not-found' | 'rejected';

export type CostRead = { readonly kind: 'read'; readonly cost: Cost } | { readonly kind: 'failed'; readonly reason: CostsFailure };

function failure(error: unknown): CostsFailure {
  if (error instanceof GatewayRejectedError) {
    return error.code === 'run_not_found' || error.code === 'item_not_found' ? 'not-found' : 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : pas de message trompeur, elle remonte
}

/** Le coût d'un run ou d'un item. */
export async function readCost(gateway: CostsGateway, target: { run: string } | { item: string }): Promise<CostRead> {
  try {
    const cost = await firstValueFrom('run' in target ? gateway.run(target.run) : gateway.item(target.item));
    return { kind: 'read', cost };
  } catch (error) {
    return { kind: 'failed', reason: failure(error) };
  }
}

/** Les coûts du mois courant (UTC) de l'horloge. Un échec après un succès garde le mois affiché et expose l'échec. */
export class CostsReport {
  private readonly subject = new BehaviorSubject<View<MonthCosts>>({ kind: 'loading' });
  private lastFailure: CostsFailure | null = null;

  constructor(private readonly gateway: CostsGateway, private readonly clock: Clock) {}

  state$(): Observable<View<MonthCosts>> {
    return this.subject.asObservable();
  }

  /** L'échec de la dernière lecture, `null` quand elle a réussi. */
  get failure(): CostsFailure | null {
    return this.lastFailure;
  }

  async load(): Promise<void> {
    try {
      const value = await firstValueFrom(this.gateway.month(currentMonth(this.clock.now())));
      this.lastFailure = null;
      this.subject.next({ kind: 'ready', value });
    } catch (error) {
      const reason = failure(error);
      this.lastFailure = reason;
      if (this.subject.value.kind !== 'ready') {
        this.subject.next({ kind: 'failed', reason });
      }
    }
  }
}
