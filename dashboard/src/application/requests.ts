import { BehaviorSubject, debounceTime, firstValueFrom, type Observable, type Subscription } from 'rxjs';
import type { AgentRequest } from '../domain/agent-request';
import { GatewayRejectedError, GatewayUnreachableError, type OperatorRefusal } from './errors';
import type { LoadFailure, View } from './usecases';

/** Lecture des demandes ouvertes et envoi d'une réponse. Chaque flux émet une fois puis se termine, ou lève une erreur de `errors.ts`. */
export interface RequestsGateway {
  listOpen(): Observable<readonly AgentRequest[]>;
  answer(id: string, answer: string): Observable<AgentRequest>;
  /** Ordonne de nouveau la reprise du run d'une demande déjà répondue. */
  resume(id: string): Observable<void>;
}

/** Ce qui change du côté des demandes, en temps réel : une demande ouverte, répondue ou en retard. Chaque émission invite à relire. */
export interface RequestsFeed {
  changes(): Observable<void>;
}

/** Délai qui regroupe une rafale d'événements (une demande ouverte vient avec le changement de statut de son item). */
export const REFRESH_DEBOUNCE_MS = 50;

export type AnswerOutcome =
  | { readonly kind: 'answered'; readonly request: AgentRequest }
  /** La réponse est enregistrée mais le run n'a pas repris : la reprise se retente côté serveur. `refusal` dit pourquoi, quand l'opérateur l'a dit. */
  | { readonly kind: 'answered-not-resumed'; readonly request: AgentRequest; readonly refusal: OperatorRefusal | null }
  /** Quelqu'un a déjà répondu : la première réponse reste retenue. */
  | { readonly kind: 'already-answered' }
  | { readonly kind: 'empty' }
  | { readonly kind: 'failed'; readonly reason: LoadFailure };

export type ResumeOutcome = { readonly kind: 'resumed' } | { readonly kind: 'failed'; readonly refusal: OperatorRefusal | null };

export function failure(error: unknown): LoadFailure {
  if (error instanceof GatewayRejectedError) {
    return 'rejected';
  }
  if (error instanceof GatewayUnreachableError) {
    return 'unreachable';
  }
  throw error; // erreur de programmation : elle remonte
}

/** Tient la liste des demandes ouvertes (« À traiter par vous ») et applique les réponses. */
export class RequestsBoard {
  private readonly subject = new BehaviorSubject<View<readonly AgentRequest[]>>({ kind: 'loading' });

  constructor(private readonly gateway: RequestsGateway) {}

  state$(): Observable<View<readonly AgentRequest[]>> {
    return this.subject.asObservable();
  }

  get current(): View<readonly AgentRequest[]> {
    return this.subject.value;
  }

  /** Relit la liste à chaque changement annoncé par le flux. La lecture reste la source de vérité : l'événement n'en est que le signal. */
  follow(feed: RequestsFeed): Subscription {
    return feed
      .changes()
      .pipe(debounceTime(REFRESH_DEBOUNCE_MS))
      .subscribe(() => void this.refresh());
  }

  /** Relit les demandes. La liste déjà affichée reste en place si la lecture échoue : elle n'est plus à jour, pas fausse. */
  async refresh(): Promise<void> {
    try {
      this.subject.next({ kind: 'ready', value: await firstValueFrom(this.gateway.listOpen()) });
    } catch (error) {
      const reason = failure(error);
      if (this.current.kind !== 'ready') {
        this.subject.next({ kind: 'failed', reason });
      }
    }
  }

  /** Relance la reprise du run après une réponse enregistrée dont la reprise a échoué. `refusal` dit pourquoi, quand l'opérateur l'a dit. */
  async resume(id: string): Promise<ResumeOutcome> {
    try {
      await firstValueFrom(this.gateway.resume(id));
      return { kind: 'resumed' };
    } catch (error) {
      failure(error);
      return { kind: 'failed', refusal: error instanceof GatewayRejectedError ? error.refusal : null };
    }
  }

  /** Envoie la réponse. La demande quitte la liste dès que le serveur l'a enregistrée, reprise du run réussie ou non. */
  async answer(id: string, text: string): Promise<AnswerOutcome> {
    const answer = text.trim();
    if (answer === '') {
      return { kind: 'empty' };
    }
    try {
      const request = await firstValueFrom(this.gateway.answer(id, answer));
      this.drop(id);
      return { kind: 'answered', request };
    } catch (error) {
      if (error instanceof GatewayRejectedError) {
        switch (error.code) {
          case 'request_already_answered':
            this.drop(id);
            return { kind: 'already-answered' };
          case 'resume_failed':
            this.drop(id);
            return { kind: 'answered-not-resumed', request: this.placeholder(id, answer), refusal: error.refusal };
          case 'invalid_request':
            return { kind: 'empty' };
        }
      }
      return { kind: 'failed', reason: failure(error) };
    }
  }

  private drop(id: string): void {
    const { current } = this;
    if (current.kind === 'ready') {
      this.subject.next({ kind: 'ready', value: current.value.filter((r) => r.id !== id) });
    }
  }

  private placeholder(id: string, answer: string): AgentRequest {
    const known = this.current.kind === 'ready' ? this.current.value.find((r) => r.id === id) : undefined;
    return { ...(known ?? EMPTY), id, state: 'answered', response: answer };
  }
}

const EMPTY: AgentRequest = {
  id: '', itemId: '', runId: '', kind: 'decision', question: '', options: [], recommended: null, resumeStep: '', sequence: 1,
  state: 'answered', response: null, deadline: new Date(0), overdue: false,
};
