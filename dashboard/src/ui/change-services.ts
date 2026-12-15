import type { Observable } from 'rxjs';
import { ChangeBoard, type ChangeGateway } from '../application/change';
import { type ChangeItem, HttpChangeGateway } from '../infrastructure/http-change-gateway';

/** The change gateway plus the read of the item, whose title and repository the page shows. */
export type ChangePageGateway = ChangeGateway & { item(itemId: string): Observable<ChangeItem> };

let services: { board: ChangeBoard; gateway: ChangePageGateway } | null = null;

/** Composition root of the change page: the tests inject a double of the gateway. */
export function configureChange(gateway: ChangePageGateway): void {
  services = { board: new ChangeBoard(gateway), gateway };
}

export function changeServices(): { board: ChangeBoard; gateway: ChangePageGateway } {
  if (services === null) {
    configureChange(new HttpChangeGateway());
  }
  return services!;
}
