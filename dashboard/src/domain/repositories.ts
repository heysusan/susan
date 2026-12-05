/** A repository of the cluster forge. Every repository can be the project of an item, under its full name `owner/repo`. */
export interface ForgeRepository {
  readonly fullName: string;
  readonly owner: string;
  readonly name: string;
  readonly private: boolean;
  readonly archived: boolean;
  readonly mirror: boolean;
  readonly empty: boolean;
  /** The registered cluster project that holds the repository; null until its first run. */
  readonly project: string | null;
}

/** The repositories of the forge as a page uses them: the choices of a project field and the two ways between project and repository. */
export interface RepositoryDirectory {
  readonly loaded: boolean;
  readonly names: readonly string[];
  /** Registered project -> full name of its repository. */
  readonly repositoryOf: ReadonlyMap<string, string>;
  /** Full name of a repository, in lower case -> the registered project that holds it. */
  readonly projectOf: ReadonlyMap<string, string>;
}

export const UNLOADED_REPOSITORIES: RepositoryDirectory = { loaded: false, names: [], repositoryOf: new Map(), projectOf: new Map() };

export function repositoryDirectoryOf(repositories: readonly ForgeRepository[]): RepositoryDirectory {
  const repositoryOf = new Map<string, string>();
  const projectOf = new Map<string, string>();
  for (const r of repositories) {
    if (r.project !== null) {
      repositoryOf.set(r.project, r.fullName);
      projectOf.set(r.fullName.toLowerCase(), r.project);
    }
  }
  return { loaded: true, names: repositories.map((r) => r.fullName), repositoryOf, projectOf };
}

/** Whether a project reference has the shape `owner/repo` of a repository of the forge. */
export const isRepositoryName = (ref: string): boolean => /^[^/\s]+\/[^/\s]+$/.test(ref);

/** What a page shows for the project of an item: `owner/repo`, the repository of a registered project, else the stored name. */
export function projectLabel(project: string | null, directory: RepositoryDirectory): string | null {
  if (project === null || isRepositoryName(project)) {
    return project;
  }
  return directory.repositoryOf.get(project) ?? project;
}

/**
 * Whether the first run of an item of `project` prepares its cluster project: a repository of the forge that no cluster project
 * holds. False while the repositories are not read, since the answer is not known yet.
 */
export function needsProjectPreparation(project: string | null, directory: RepositoryDirectory): boolean {
  return project !== null && isRepositoryName(project) && directory.loaded && !directory.projectOf.has(project.toLowerCase());
}

export type ProjectChoice =
  | { readonly kind: 'chosen'; readonly project: string }
  | { readonly kind: 'missing' | 'unknown-repository' | 'not-a-repository' };

/**
 * The project typed in a project field, as stored on a new item: a repository of the forge under its listed name. While the list
 * of the repositories is not read, any name of the shape `owner/repo` passes.
 */
export function projectChoice(typed: string, directory: RepositoryDirectory): ProjectChoice {
  const value = typed.trim();
  if (value === '') {
    return { kind: 'missing' };
  }
  if (!directory.loaded) {
    return isRepositoryName(value) ? { kind: 'chosen', project: value } : { kind: 'not-a-repository' };
  }
  const listed = directory.names.find((n) => n.toLowerCase() === value.toLowerCase());
  return listed === undefined ? { kind: 'unknown-repository' } : { kind: 'chosen', project: listed };
}
