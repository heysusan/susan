import { RequestsBoard, type RequestsFeed } from '../application/requests';
import { HttpRequestsGateway } from '../infrastructure/http-requests-gateway';
import { MercureRequestsFeed } from '../infrastructure/mercure-requests-feed';
import { realtime } from './services';

let current: RequestsBoard | null = null;
let feed: RequestsFeed | null = null;

/** Racine de composition de la page « À traiter par vous » : les tests y injectent un double de la passerelle. */
export function configureRequests(board: RequestsBoard, requestsFeed: RequestsFeed | null = null): void {
  current = board;
  feed = requestsFeed;
}

export function requestsBoard(): RequestsBoard {
  current ??= new RequestsBoard(new HttpRequestsGateway());
  return current;
}

/** Le flux temps réel. Sans lui la page reste correcte : elle se relit à l'ouverture et au bouton Actualiser. */
export function requestsFeed(): RequestsFeed {
  feed ??= new MercureRequestsFeed(realtime());
  return feed;
}
