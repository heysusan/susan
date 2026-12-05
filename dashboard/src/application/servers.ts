import { BehaviorSubject, firstValueFrom, type Observable } from 'rxjs';
import type { Server } from '../domain/server';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';
import type { LoadFailure, View } from './usecases';

/** Lecture et écriture de la liste des serveurs. Chaque flux émet une fois puis se termine, ou lève une erreur de `errors.ts`. */
export interface ServersGateway {
  list(): Observable<readonly Server[]>;
  register(name: string, url: string): Observable<Server>;
  remove(id: string): Observable<void>;
}

export interface ServersState {
  readonly list: View<readonly Server[]>;
  /** Vrai pendant qu'on sonde les serveurs : la liste précédente reste affichée. */
  readonly checking: boolean;
}

export type RegistrationOutcome =
  | { readonly kind: 'registered'; readonly server: Server }
  /** Le serveur du dashboard a refusé la saisie : `field` dit laquelle, `problem` pourquoi. */
  | { readonly kind: 'refused'; readonly field: 'name' | 'url'; readonly problem: 'invalid' | 'taken' }
  | { readonly kind: 'failed'; readonly reason: LoadFailure };

export type RemovalOutcome =
  | { readonly kind: 'removed'; readonly server: Server }
  | { readonly kind: 'failed'; readonly reason: LoadFailure };

function failure(error: unknown): LoadFailure {
  if (error instanceof GatewayRejectedError) {
    return 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : pas de message trompeur, elle remonte
}

/** Tient la liste des serveurs, leur état de joignabilité, et applique l'enregistrement et le retrait. */
export class ServersBoard {
  private readonly subject = new BehaviorSubject<ServersState>({ list: { kind: 'loading' }, checking: false });

  constructor(private readonly gateway: ServersGateway) {}

  state$(): Observable<ServersState> {
    return this.subject.asObservable();
  }

  get current(): ServersState {
    return this.subject.value;
  }

  /** Relit la liste, et donc sonde les serveurs. La liste déjà affichée reste en place pendant ce temps. */
  async refresh(): Promise<void> {
    const { list } = this.current;
    this.subject.next({ list: list.kind === 'ready' ? list : { kind: 'loading' }, checking: true });
    try {
      const servers = await firstValueFrom(this.gateway.list());
      this.subject.next({ list: { kind: 'ready', value: servers }, checking: false });
    } catch (error) {
      this.subject.next({ list: { kind: 'failed', reason: failure(error) }, checking: false });
    }
  }

  async register(name: string, url: string): Promise<RegistrationOutcome> {
    let server: Server;
    try {
      server = await firstValueFrom(this.gateway.register(name, url));
    } catch (error) {
      if (error instanceof GatewayRejectedError) {
        const refused = refusal(error.code);
        if (refused !== null) {
          return refused;
        }
      }
      return { kind: 'failed', reason: failure(error) };
    }
    const { list } = this.current;
    if (list.kind === 'ready') {
      this.subject.next({ list: { kind: 'ready', value: [...list.value, server] }, checking: this.current.checking });
    }
    // Le serveur vient d'être ajouté sans sondage : on relit la liste pour savoir s'il répond.
    // refresh() traite ses échecs connus ; une erreur de programmation remonte comme rejet non géré, volontairement.
    void this.refresh();
    return { kind: 'registered', server };
  }

  /** Retire le serveur de la liste tout de suite, et le remet à sa place si le retrait échoue. */
  async remove(id: string): Promise<RemovalOutcome | null> {
    const { list } = this.current;
    if (list.kind !== 'ready') {
      return null;
    }
    const index = list.value.findIndex((s) => s.id === id);
    const server = list.value[index];
    if (server === undefined) {
      return null;
    }
    this.subject.next({ list: { kind: 'ready', value: list.value.filter((s) => s.id !== id) }, checking: this.current.checking });
    try {
      await firstValueFrom(this.gateway.remove(id));
    } catch (error) {
      if (!(error instanceof GatewayRejectedError && error.code === 'server_not_found')) {
        this.restore(server, index);
        return { kind: 'failed', reason: failure(error) };
      }
      // Déjà retiré ailleurs : le résultat voulu est atteint.
    }
    return { kind: 'removed', server };
  }

  private restore(server: Server, index: number): void {
    const { list } = this.current;
    if (list.kind === 'ready') {
      const value = [...list.value];
      value.splice(index, 0, server);
      this.subject.next({ list: { kind: 'ready', value }, checking: this.current.checking });
    }
  }
}

function refusal(code: string | null): RegistrationOutcome | null {
  switch (code) {
    case 'invalid_server_name':
      return { kind: 'refused', field: 'name', problem: 'invalid' };
    case 'server_name_taken':
      return { kind: 'refused', field: 'name', problem: 'taken' };
    case 'invalid_server_url':
      return { kind: 'refused', field: 'url', problem: 'invalid' };
    case 'server_url_taken':
      return { kind: 'refused', field: 'url', problem: 'taken' };
    default:
      return null;
  }
}
