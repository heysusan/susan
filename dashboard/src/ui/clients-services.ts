import { ClientDirectory } from '../application/clients';
import type { Clock } from '../application/ports';
import { HttpClientsGateway } from '../infrastructure/http-clients-gateway';
import { systemClock } from '../infrastructure/system-clock';

let current: ClientDirectory | null = null;
let clock: Clock = systemClock;

/** Composition root of the Clients page: the tests inject a double of the gateway and a fixed clock here. */
export function configureClients(directory: ClientDirectory, pageClock: Clock): void {
  current = directory;
  clock = pageClock;
}

export function clientDirectory(): ClientDirectory {
  current ??= new ClientDirectory(new HttpClientsGateway(), clock);
  return current;
}

/** The clock the page reads the relative times with. */
export function clientsClock(): Clock {
  return clock;
}
