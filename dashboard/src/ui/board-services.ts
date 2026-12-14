import { fromEvent, map, startWith, type Subscription } from 'rxjs';
import type { BacklogFeed } from '../application/backlog';
import { ChangeBoard, type PageVisibility } from '../application/board';
import type { ViewStore } from '../application/kanban';
import { FollowConversation } from '../application/conversation';
import { HttpBacklogGateway } from '../infrastructure/http-backlog-gateway';
import { HttpEstimateGateway } from '../infrastructure/http-board-gateway';
import { HttpKanbanGateway } from '../infrastructure/http-kanban-gateway';
import { LocalStorageViews } from '../infrastructure/local-storage-views';
import { MercureBacklogFeed } from '../infrastructure/mercure-backlog-feed';
import { systemClock } from '../infrastructure/system-clock';
import { requestsBoard, requestsFeed } from './requests-services';
import { conversationGateway } from './run-conversation';
import { realtime } from './services';

let current: ChangeBoard | null = null;
let feed: BacklogFeed | null = null;
let visibility: PageVisibility | null = null;
let views: ViewStore | null = null;

/** Composition root of the « Tableau » page: the tests inject doubles here. */
export function configureBoard(
  board: ChangeBoard,
  backlogFeed: BacklogFeed | null = null,
  pageVisibility: PageVisibility | null = null,
  viewStore: ViewStore | null = null,
): void {
  current = board;
  feed = backlogFeed;
  visibility = pageVisibility;
  views = viewStore;
}

export function changeBoard(): ChangeBoard {
  current ??= new ChangeBoard(new HttpBacklogGateway(), new HttpKanbanGateway(), new HttpEstimateGateway(), systemClock);
  return current;
}

/** The realtime feed, on the single connection of the page. */
export function boardFeed(): BacklogFeed {
  feed ??= new MercureBacklogFeed(realtime());
  return feed;
}

/** The visibility of the document: its current value, then each change. */
export function pageVisibility(): PageVisibility {
  const visible = (): boolean => document.visibilityState === 'visible';
  visibility ??= { visible$: fromEvent(document, 'visibilitychange').pipe(map(visible), startWith(visible())) };
  return visibility;
}

/** The views saved in this browser. */
export function savedViews(): ViewStore {
  views ??= new LocalStorageViews();
  return views;
}

/** The conversation of the run `runId`, followed on the requests feed and answered through the requests board of « À traiter ». */
export function followConversation(runId: string): { readonly follow: FollowConversation; readonly following: Subscription } {
  const follow = new FollowConversation(runId, conversationGateway(), requestsBoard());
  return { follow, following: follow.follow(requestsFeed()) };
}
