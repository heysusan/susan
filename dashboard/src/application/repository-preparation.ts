import { firstValueFrom, type Observable } from 'rxjs';
import type { FileAction, Readiness } from '../domain/readiness';
import { GatewayRejectedError, GatewayUnreachableError, type OperatorRefusal } from './errors';

/** A file of the proposal the person confirmed, without its content. */
export interface ConfirmedFile {
  readonly path: string;
  readonly action: FileAction;
}

/** What the operator committed; `commit` is null when the repository lacked nothing. */
export interface Committed {
  readonly branch: string;
  readonly commit: string | null;
}

/** Reading the readiness of a repository and committing its preparation. Each stream emits once then completes, or raises an error of `errors.ts`. */
export interface PreparationGateway {
  readiness(repository: string): Observable<Readiness>;
  prepare(repository: string, files: readonly ConfirmedFile[]): Observable<Committed>;
}

/**
 * Why a read or a commit failed. `outdated`: the repository changed since the readiness was read, nothing was committed.
 * `sign-in`, `cross-site`: the write gates of the dashboard. `refused`: the server or the operator said why in `refusal`.
 */
export type PreparationFailure = 'unreachable' | 'outdated' | 'sign-in' | 'cross-site' | 'refused';

export type ReadinessOutcome =
  | { readonly kind: 'ready'; readonly value: Readiness }
  | { readonly kind: 'failed'; readonly reason: PreparationFailure; readonly refusal: OperatorRefusal | null };

export type PrepareOutcome =
  | { readonly kind: 'committed'; readonly value: Committed }
  | { readonly kind: 'failed'; readonly reason: PreparationFailure; readonly refusal: OperatorRefusal | null };

const failureOf = (error: unknown): { reason: PreparationFailure; refusal: OperatorRefusal | null } => {
  if (error instanceof GatewayUnreachableError) return { reason: 'unreachable', refusal: null };
  if (!(error instanceof GatewayRejectedError)) throw error; // programming error: it goes up
  switch (error.code) {
    case 'preparation_outdated':
      return { reason: 'outdated', refusal: error.refusal };
    case 'sign_in_required':
      return { reason: 'sign-in', refusal: null };
    case 'cross_site_request':
      return { reason: 'cross-site', refusal: null };
    default:
      return { reason: 'refused', refusal: error.refusal };
  }
};

/**
 * The preparation of the repositories of a page: one read of the readiness per repository, shared by every card and lane
 * that shows it, read again after a commit.
 */
export class RepositoryPreparation {
  private readonly reads = new Map<string, Promise<ReadinessOutcome>>();

  constructor(private readonly gateway: PreparationGateway) {}

  /** The readiness of `repository`, read once; `fresh` reads it again. */
  readiness(repository: string, fresh = false): Promise<ReadinessOutcome> {
    let read = this.reads.get(repository);
    if (read === undefined || fresh) {
      read = firstValueFrom(this.gateway.readiness(repository)).then(
        (value): ReadinessOutcome => ({ kind: 'ready', value }),
        (error: unknown): ReadinessOutcome => ({ kind: 'failed', ...failureOf(error) }),
      );
      this.reads.set(repository, read);
    }
    return read;
  }

  /** Commits the files the person saw in the proposal of `readiness`, then forgets the readiness read. */
  async prepare(readiness: Readiness): Promise<PrepareOutcome> {
    const files = readiness.proposal.map((f) => ({ path: f.path, action: f.action }));
    try {
      const value = await firstValueFrom(this.gateway.prepare(readiness.repository, files));
      return { kind: 'committed', value };
    } catch (error) {
      return { kind: 'failed', ...failureOf(error) };
    } finally {
      this.reads.delete(readiness.repository); // after a commit, or a refusal, the repository may have changed
    }
  }
}
