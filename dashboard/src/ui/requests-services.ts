import { RequestsBoard, type RequestsFeed } from '../application/requests';
import type { Observable } from 'rxjs';
import type { ChangeGateway } from '../application/change';
import { type ChangeItem, HttpChangeGateway } from '../infrastructure/http-change-gateway';
import { HttpRequestsGateway } from '../infrastructure/http-requests-gateway';
import { MercureRequestsFeed } from '../infrastructure/mercure-requests-feed';
import { realtime } from './services';

let current: RequestsBoard | null = null;
let feed: RequestsFeed | null = null;
let reviews: ReviewReads | null = null;

/** The reads that turn a review decision into its card: the review of the item, then the item for its change name. */
export type ReviewReads = Pick<ChangeGateway, 'review'> & { item(itemId: string): Observable<ChangeItem> };

/** Racine de composition de la page « À traiter par vous » : les tests y injectent un double de la passerelle. */
export function configureRequests(board: RequestsBoard, requestsFeed: RequestsFeed | null = null, reviewReads: ReviewReads | null = null): void {
  current = board;
  feed = requestsFeed;
  reviews = reviewReads;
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

export function reviewReads(): ReviewReads {
  reviews ??= new HttpChangeGateway();
  return reviews;
}
