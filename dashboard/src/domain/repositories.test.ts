import { describe, expect, it } from 'vitest';
import { isRepositoryName, needsProjectPreparation, projectChoice, projectLabel, repositoryDirectoryOf, UNLOADED_REPOSITORIES, type ForgeRepository } from './repositories';

const repo = (fullName: string, project: string | null = null): ForgeRepository => {
  const [owner = '', name = ''] = fullName.split('/');
  return { fullName, owner, name, private: false, archived: false, mirror: false, empty: false, project };
};

const directory = repositoryDirectoryOf([repo('heysusan/susan-dev', 'susan'), repo('acme/api'), repo('acme/web', 'gladia')]);

describe('isRepositoryName', () => {
  it.each([
    ['acme/api', true],
    ['susan', false],
    ['acme/', false],
    ['/api', false],
    ['a/b/c', false],
  ])('%s is an owner/repo name: %s', (ref, want) => {
    expect(isRepositoryName(ref)).toBe(want);
  });
});

describe('repositoryDirectoryOf', () => {
  it('lists the full names in the order of the API and maps the registered projects both ways', () => {
    expect(directory.names).toEqual(['heysusan/susan-dev', 'acme/api', 'acme/web']);
    expect(directory.loaded).toBe(true);
    expect(directory.repositoryOf.get('susan')).toBe('heysusan/susan-dev');
    expect(directory.projectOf.get('acme/web')).toBe('gladia');
    expect(directory.projectOf.has('acme/api')).toBe(false);
  });

  it('maps a repository to its project without case', () => {
    expect(projectLabel('susan', directory)).toBe('heysusan/susan-dev');
    expect(directory.projectOf.get('heysusan/susan-dev')).toBe('susan');
  });

  it('is not loaded before the list is read', () => {
    expect(UNLOADED_REPOSITORIES.loaded).toBe(false);
    expect(UNLOADED_REPOSITORIES.names).toEqual([]);
  });
});

describe('projectLabel', () => {
  it('shows a registered project as its repository', () => {
    expect(projectLabel('susan', directory)).toBe('heysusan/susan-dev');
  });

  it('shows an owner/repo as is', () => {
    expect(projectLabel('acme/api', directory)).toBe('acme/api');
  });

  it('shows the stored name of a project without known repository, and null for no project', () => {
    expect(projectLabel('legacy', directory)).toBe('legacy');
    expect(projectLabel('susan', UNLOADED_REPOSITORIES)).toBe('susan');
    expect(projectLabel(null, directory)).toBeNull();
  });
});

describe('projectChoice', () => {
  it('stores a listed repository under its listed name', () => {
    expect(projectChoice(' ACME/Api ', directory)).toEqual({ kind: 'chosen', project: 'acme/api' });
  });

  it('refuses an empty field, and a name that no repository carries', () => {
    expect(projectChoice('  ', directory)).toEqual({ kind: 'missing' });
    expect(projectChoice('susan', directory)).toEqual({ kind: 'unknown-repository' });
    expect(projectChoice('acme/nope', directory)).toEqual({ kind: 'unknown-repository' });
  });

  it('takes any owner/repo while the list is not read', () => {
    expect(projectChoice('acme/new', UNLOADED_REPOSITORIES)).toEqual({ kind: 'chosen', project: 'acme/new' });
    expect(projectChoice('susan', UNLOADED_REPOSITORIES)).toEqual({ kind: 'not-a-repository' });
  });
});

describe('needsProjectPreparation', () => {
  it.each([
    ['acme/api', directory, true],
    ['ACME/API', directory, true],
    ['acme/web', directory, false],
    ['susan', directory, false],
    [null, directory, false],
    ['acme/api', UNLOADED_REPOSITORIES, false],
  ] as const)('%s prepares its project at its first run: %s', (project, dir, want) => {
    expect(needsProjectPreparation(project, dir)).toBe(want);
  });
});
