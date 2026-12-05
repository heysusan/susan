import { ClientProfile } from '../application/client';
import { HttpClientsGateway } from '../infrastructure/http-clients-gateway';
import { HttpKanbanGateway } from '../infrastructure/http-kanban-gateway';
import { HttpRepositoriesGateway } from '../infrastructure/http-repositories-gateway';

let current: ClientProfile | null = null;

/** Composition root of the page of a client: the tests inject a profile over doubles here. */
export function configureClient(profile: ClientProfile): void {
  current = profile;
}

export function clientProfile(): ClientProfile {
  current ??= new ClientProfile(new HttpClientsGateway(), new HttpRepositoriesGateway(), new HttpKanbanGateway());
  return current;
}
