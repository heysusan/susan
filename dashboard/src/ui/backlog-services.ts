import { BacklogBoard, type BacklogFeed } from '../application/backlog';
import { HttpBacklogGateway } from '../infrastructure/http-backlog-gateway';
import { HttpRunsGateway } from '../infrastructure/http-gateway';
import { MercureBacklogFeed } from '../infrastructure/mercure-backlog-feed';
import { systemClock } from '../infrastructure/system-clock';
import { realtime } from './services';

let current: BacklogBoard | null = null;
let feed: BacklogFeed | null = null;

/** Racine de composition de la page « Backlog » : les tests y injectent des doubles. */
export function configureBacklog(board: BacklogBoard, backlogFeed: BacklogFeed | null = null): void {
  current = board;
  feed = backlogFeed;
}

export function backlogBoard(): BacklogBoard {
  current ??= new BacklogBoard(new HttpBacklogGateway(), new HttpRunsGateway(), systemClock);
  return current;
}

/** Le flux temps réel, sur la connexion unique de la page. */
export function backlogFeed(): BacklogFeed {
  feed ??= new MercureBacklogFeed(realtime());
  return feed;
}
