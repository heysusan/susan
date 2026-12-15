/** The build branch of an item on the forge, as the last read of the forge found it. */
export interface BuildBranch {
  readonly name: string;
  /** The default branch of the repository, which the branch is compared with. */
  readonly defaultBranch: string;
  /** Commits of the branch that the default branch does not hold: 0 once it is merged. */
  readonly ahead: number;
  /** The number of the open pull request of the branch; null when none is open. */
  readonly pullRequest: number | null;
}

/** Each segment escaped, the slashes kept. */
const path = (...parts: readonly string[]): string => parts.flatMap((p) => p.split('/')).map(encodeURIComponent).join('/');

const base = (forge: string): string => forge.replace(/\/+$/, '');

/** The page of a pull request of a repository on the forge; null without repository, number or forge. */
export function pullRequestUrl(repository: string | null, number: number | null, forge: string): string | null {
  return forge === '' || repository === null || number === null ? null : `${base(forge)}/${path(repository)}/pulls/${number}`;
}

/** The page of an owner, user or organisation, on the forge; null without forge. */
export function forgeOwnerUrl(owner: string, forge: string): string | null {
  return forge === '' ? null : `${base(forge)}/${path(owner)}`;
}

/** The page of a branch of a repository on the forge; null without repository or forge. */
export function branchUrl(repository: string | null, branch: string, forge: string): string | null {
  return forge === '' || repository === null ? null : `${base(forge)}/${path(repository)}/src/branch/${path(branch)}`;
}
