import { ServersBoard } from '../application/servers';
import { HttpServersGateway } from '../infrastructure/http-servers-gateway';

let current: ServersBoard | null = null;

/** Racine de composition de la page des serveurs : les tests y injectent un double de la passerelle. */
export function configureServers(board: ServersBoard): void {
  current = board;
}

export function serversBoard(): ServersBoard {
  current ??= new ServersBoard(new HttpServersGateway());
  return current;
}
