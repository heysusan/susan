import type { Clock, RealtimeConnection } from '../application/ports';
import type { RunControlGateway } from '../application/run-control';
import { ShowRunWorkflow } from '../application/run-workflow';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import { HttpRunsGateway } from '../infrastructure/http-gateway';
import { HttpRequestsGateway } from '../infrastructure/http-requests-gateway';
import { HttpRunControlGateway } from '../infrastructure/http-run-control-gateway';
import { HttpRunWorkflowGateway } from '../infrastructure/http-run-workflow-gateway';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { MercureFeed } from '../infrastructure/mercure-feed';
import { systemClock } from '../infrastructure/system-clock';

export interface Services {
  readonly showRuns: ShowRuns;
  readonly followRun: FollowRun;
  readonly watchSource: WatchSource;
  readonly clock: Clock;
  /** La définition du workflow d'un run, pour les acteurs de son diagramme de séquence ; sans elle, le diagramme montre les étapes seules. */
  readonly runWorkflows?: ShowRunWorkflow;
  /** La connexion temps réel de la page, partagée par le flux des runs et celui des demandes. */
  readonly realtime?: RealtimeConnection;
  /** L'annulation d'un run depuis sa page. */
  readonly runControl?: RunControlGateway;
}

let current: Services | null = null;
let defaultRealtime: RealtimeConnection | null = null;

/** Racine de composition : les éléments y lisent leurs cas d'usage ; les tests y injectent des doubles. */
export function configure(services: Services): void {
  current = services;
}

/** La passerelle d'annulation des runs : celle de la racine de composition, sinon l'API HTTP. */
export function runControl(): RunControlGateway {
  return services().runControl ?? new HttpRunControlGateway();
}

/** Une seule connexion Mercure par page, aux sujets des runs et des demandes. */
export function realtime(): RealtimeConnection {
  return current?.realtime ?? (defaultRealtime ??= new MercureConnection(document.documentElement.getAttribute('data-mercure-hub') ?? '/.well-known/mercure'));
}

export function services(): Services {
  if (current === null) {
    const gateway = new HttpRunsGateway();
    const connection = realtime();
    const feed = new MercureFeed(connection);
    const requests = new HttpRequestsGateway();
    current = { showRuns: new ShowRuns(gateway, feed, requests), followRun: new FollowRun(gateway, feed, requests), watchSource: new WatchSource(gateway, feed), clock: systemClock, runWorkflows: new ShowRunWorkflow(new HttpRunWorkflowGateway()), realtime: connection };
  }
  return current;
}
