import { RepositoryCatalog } from '../application/repositories';
import { HttpRepositoriesGateway } from '../infrastructure/http-repositories-gateway';

let current: RepositoryCatalog | null = null;

/** Composition root of the repositories of the forge, shared by the pages: the tests inject a double here. */
export function configureRepositories(catalog: RepositoryCatalog): void {
  current = catalog;
}

export function repositoryCatalog(): RepositoryCatalog {
  current ??= new RepositoryCatalog(new HttpRepositoriesGateway());
  return current;
}
