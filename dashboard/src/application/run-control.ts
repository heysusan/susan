import { lastValueFrom, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';

/** Annulation d'un run. Le flux se termine une fois la demande acceptée, ou lève une erreur de `errors.ts`. */
export interface RunControlGateway {
  cancel(runId: string): Observable<void>;
}

/** Pourquoi l'annulation n'a pas eu lieu, dans les termes de la personne qui l'a demandée. */
export type CancelFailure =
  | 'unreachable' // le serveur du dashboard ou l'opérateur ne répond pas
  | 'run-finished' // le run s'est terminé avant l'annulation
  | 'run-not-found' // l'opérateur ne connaît plus ce run
  | 'cross-site' // la demande vient d'un autre site
  | 'rejected'; // tout autre refus

export type CancelOutcome = { readonly kind: 'requested' } | { readonly kind: 'failed'; readonly reason: CancelFailure };

/** Code stable du Problem renvoyé par l'API, vers la cause. */
const BY_CODE: Readonly<Record<string, CancelFailure>> = {
  run_finished: 'run-finished',
  run_not_found: 'run-not-found',
  operator_unreachable: 'unreachable',
  cross_site_request: 'cross-site',
};

function failure(error: unknown): CancelFailure {
  if (error instanceof GatewayRejectedError) {
    return (error.code !== null ? BY_CODE[error.code] : undefined) ?? 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : pas de message trompeur, elle remonte
}

export async function cancelRun(gateway: RunControlGateway, runId: string): Promise<CancelOutcome> {
  try {
    await lastValueFrom(gateway.cancel(runId), { defaultValue: undefined });
    return { kind: 'requested' };
  } catch (error) {
    return { kind: 'failed', reason: failure(error) };
  }
}
