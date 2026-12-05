import { catchError, map, type Observable, of, startWith } from 'rxjs';
import type { RunWorkflow } from '../domain/run-workflow';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';

/** Lecture du workflow d'un run. Le flux émet une fois puis se termine, ou lève une erreur de `errors.ts`. */
export interface RunWorkflowGateway {
  workflowOf(runId: string): Observable<RunWorkflow>;
}

/** Pourquoi le workflow d'un run ne s'affiche pas, dans les termes de la personne qui le consulte. */
export type WorkflowFailure =
  | 'unreachable' // le serveur du dashboard ne répond pas
  | 'rejected' // le serveur du dashboard a rencontré un problème
  | 'run-not-found'
  | 'run-has-no-server' // le run n'a été lu que dans le dossier d'états : aucun serveur à interroger
  | 'workflow-not-held' // le run vient de l'opérateur et le dashboard n'a pas le fichier de son workflow
  | 'server-not-registered' // le serveur qui l'a produit n'est plus enregistré
  | 'workflow-not-found' // le serveur ne connaît plus ce workflow
  | 'server-unreachable'; // le serveur du run ne répond pas

export type RunWorkflowView =
  | { readonly kind: 'loading' }
  | { readonly kind: 'ready'; readonly value: RunWorkflow }
  | { readonly kind: 'failed'; readonly reason: WorkflowFailure };

/** Code stable du Problem renvoyé par l'API, vers la cause. */
const BY_CODE: Readonly<Record<string, WorkflowFailure>> = {
  run_not_found: 'run-not-found',
  run_has_no_server: 'run-has-no-server',
  server_not_registered: 'server-not-registered',
  workflow_not_found: 'workflow-not-found',
  server_unreachable: 'server-unreachable',
};

/**
 * L'API répond `run_has_no_server` aux deux cas ; seul son `detail` dit le cas de l'opérateur.
 * ponytail: match on the text that cmd/nexus-dashboard/runs_test.go pins; a typed field in the Problem if a third case appears.
 */
const NOT_HELD = 'does not hold';

function failure(error: unknown): WorkflowFailure {
  if (error instanceof GatewayRejectedError) {
    if (error.code === 'run_has_no_server' && error.detail?.includes(NOT_HELD) === true) {
      return 'workflow-not-held';
    }
    return (error.code !== null ? BY_CODE[error.code] : undefined) ?? 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : pas de message trompeur, elle remonte
}

export class ShowRunWorkflow {
  constructor(private readonly gateway: RunWorkflowGateway) {}

  execute(runId: string): Observable<RunWorkflowView> {
    return this.gateway.workflowOf(runId).pipe(
      map((value): RunWorkflowView => ({ kind: 'ready', value })),
      catchError((error: unknown) => of<RunWorkflowView>({ kind: 'failed', reason: failure(error) })),
      startWith<RunWorkflowView>({ kind: 'loading' }),
    );
  }
}
