import { firstValueFrom, type Observable } from 'rxjs';
import { repositoryDirectoryOf, UNLOADED_REPOSITORIES, type ForgeRepository, type RepositoryDirectory } from '../domain/repositories';
import { GatewayRejectedError, GatewayUnreachableError } from './errors';

/** Reading the repositories of the forge. The stream emits every repository once then completes, or raises an error of `errors.ts`. */
export interface RepositoriesGateway {
  all(): Observable<readonly ForgeRepository[]>;
}

/**
 * The repositories of the forge for the life of a page: one read, shared. When the server does not give them, the page gets the
 * unloaded directory, keeps a free project field, and the next load reads again.
 */
export class RepositoryCatalog {
  private read: Promise<RepositoryDirectory> | null = null;

  constructor(private readonly gateway: RepositoriesGateway) {}

  load(): Promise<RepositoryDirectory> {
    this.read ??= firstValueFrom(this.gateway.all()).then(repositoryDirectoryOf, (e: unknown) => {
      if (!(e instanceof GatewayUnreachableError) && !(e instanceof GatewayRejectedError)) {
        throw e;
      }
      this.read = null;
      return UNLOADED_REPOSITORIES;
    });
    return this.read;
  }
}
