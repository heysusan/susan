import { RepositoryPreparation } from '../application/repository-preparation';
import { HttpPreparationGateway } from '../infrastructure/http-preparation-gateway';

let current: RepositoryPreparation | null = null;

/** Composition root of « Préparer le dépôt »: the tests inject a preparation over a double here. */
export function configurePreparation(preparation: RepositoryPreparation): void {
  current = preparation;
}

export function repositoryPreparation(): RepositoryPreparation {
  current ??= new RepositoryPreparation(new HttpPreparationGateway());
  return current;
}
