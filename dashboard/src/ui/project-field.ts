import type { ProjectChoice, RepositoryDirectory } from '../domain/repositories';
import { PROJECT_REQUIRED, REPOSITORY_NAME_EXPECTED, REPOSITORY_UNKNOWN } from './backlog-messages';
import { h } from './dom';

/** Identifier of the suggestion list of the project fields: one per shadow root, since `list` does not cross its boundary. */
export const REPOSITORY_LIST_ID = 'forge-repositories';

/** The suggestion list of the project fields of a page, empty until the repositories are read. */
export const repositoryList = (): HTMLDataListElement => h('datalist', { id: REPOSITORY_LIST_ID }) as HTMLDataListElement;

/** Fills the suggestion list with the full names of the repositories, once per directory. */
export function fillRepositoryList(list: HTMLDataListElement, directory: RepositoryDirectory): void {
  if (list.childElementCount === directory.names.length && [...list.options].every((o, i) => o.value === directory.names[i])) {
    return;
  }
  list.replaceChildren(...directory.names.map((name) => h('option', { value: name })));
}

/** What to say under a project field that holds no repository; null for a chosen one. */
export function projectChoiceError(choice: ProjectChoice): string | null {
  switch (choice.kind) {
    case 'chosen':
      return null;
    case 'missing':
      return PROJECT_REQUIRED;
    case 'unknown-repository':
      return REPOSITORY_UNKNOWN;
    case 'not-a-repository':
      return REPOSITORY_NAME_EXPECTED;
  }
}
