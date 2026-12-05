import { readFileSync } from 'node:fs';
import {
  backlogOrder,
  CHANGE_NAME,
  CHANGE_TYPES,
  cardActions,
  changeNameOf,
  isTypedChangeName,
  prefilledChangeNameOf,
  draftingRequestOf,
  LAUNCH_GRACE_MS,
  lastRunOf,
  type BacklogItem,
  type LastRun,
} from './backlog';
import { repositoryDirectoryOf } from './repositories';

const item = (over: Partial<BacklogItem> = {}): BacklogItem => ({
  id: 'i1',
  type: 'Task',
  title: 'Export CSV des runs',
  description: 'Un bouton sur la page des runs.',
  priority: 'P2',
  project: 'susan',
  change: 'feat-export-csv-des-runs',
  status: 'backlog',
  blocked: false,
  runs: [],
  progress: null,
  ...over,
});

const launchedAt = new Date(Date.UTC(2026, 10, 24, 9, 0, 0));
const after = (ms: number) => new Date(launchedAt.getTime() + ms);
const local = { localWrites: true } as const;
const none: LastRun = { kind: 'none' };

describe('backlogOrder', () => {
  it('orders the cards by priority, then by title (Order of the cards)', () => {
    const items = [
      item({ id: 'a', title: 'Export CSV', priority: 'P2' }),
      item({ id: 'b', title: 'Audit', priority: 'P0' }),
      item({ id: 'c', title: 'Badge', priority: 'P2' }),
    ];
    expect([...items].sort(backlogOrder).map((i) => i.title)).toEqual(['Audit', 'Badge', 'Export CSV']);
  });
});

describe('changeNameOf', () => {
  it('lowers the title and joins its words with a dash', () => {
    expect(changeNameOf('Export CSV des runs')).toBe('export-csv-des-runs');
  });

  it('removes accents and punctuation (Title with accents and punctuation)', () => {
    expect(changeNameOf("Éditer l'état : brouillon !")).toBe('editer-l-etat-brouillon');
  });

  it('cuts a long title at 60 characters without a trailing dash', () => {
    const title = 'Ajouter un export des runs au format CSV depuis la page de liste des runs du tableau';
    const name = changeNameOf(title.padEnd(90, ' x'));
    expect(name.length).toBeLessThanOrEqual(60);
    expect(name.endsWith('-')).toBe(false);
    expect(name).toMatch(CHANGE_NAME);
  });
});

describe('Type prefix of a change name (pack openspec-tdd 0.11.0)', () => {
  it('follows the type list shared with the Go domain', () => {
    const fixture: unknown = JSON.parse(readFileSync(new URL('../../../internal/projects/domain/testdata/change-types.json', import.meta.url), 'utf8'));
    expect(CHANGE_TYPES).toEqual(fixture);
  });

  it('reads a name that starts with a type and a dash as typed', () => {
    expect(isTypedChangeName('feat-export-csv')).toBe(true);
    expect(isTypedChangeName('fix-x')).toBe(true);
  });

  it('reads a name without a known type, or with nothing after it, as untyped', () => {
    for (const name of ['feat', 'feat-', 'feature-export', 'export-csv', '']) {
      expect(isTypedChangeName(name), name).toBe(false);
    }
  });

  it('prefills feat- before the slug of the title', () => {
    expect(prefilledChangeNameOf("Éditer l'état : brouillon !")).toBe('feat-editer-l-etat-brouillon');
  });

  it('cuts a long prefilled name at 60 characters without a trailing dash', () => {
    const name = prefilledChangeNameOf('a'.repeat(54) + ' bcdef');
    expect(name).toBe('feat-' + 'a'.repeat(54));
    expect(prefilledChangeNameOf('x'.repeat(80))).toHaveLength(60);
    expect(name).toMatch(CHANGE_NAME);
  });

  it('prefills nothing for an empty title', () => {
    expect(prefilledChangeNameOf('  ')).toBe('');
  });
});

describe('draftingRequestOf', () => {
  it('joins the title and the description with an empty line', () => {
    expect(draftingRequestOf(item())).toBe('Export CSV des runs\n\nUn bouton sur la page des runs.');
  });

  it('gives the title alone when the description is empty', () => {
    expect(draftingRequestOf(item({ description: '' }))).toBe('Export CSV des runs');
  });
});

describe('lastRunOf', () => {
  it('counts a run launched by the page as pending during the grace delay (Run not yet listed)', () => {
    expect(lastRunOf('r1', 'not-found', launchedAt, after(LAUNCH_GRACE_MS - 1))).toEqual({ kind: 'launched', id: 'r1' });
  });

  it('gives an unknown run once the grace delay is over (Run still unknown)', () => {
    expect(lastRunOf('r1', 'not-found', launchedAt, after(30_000))).toEqual({ kind: 'not-found', id: 'r1' });
  });

  it('gives an unknown run after a reload, without a launch time (Run still unknown)', () => {
    expect(lastRunOf('r1', 'not-found', null, after(0))).toEqual({ kind: 'not-found', id: 'r1' });
  });

  it('lists a run that the runs API returns', () => {
    expect(lastRunOf('r1', 'running', null, after(0))).toEqual({ kind: 'listed', id: 'r1', status: 'running' });
  });

  it('gives none for an item without run', () => {
    expect(lastRunOf(null, 'not-found', null, after(0))).toEqual(none);
  });
});

describe('cardActions', () => {
  it('offers Prêt and the drafting run for an idea without run', () => {
    expect(cardActions(item(), none, local)).toEqual({
      confirm: true, draft: true, draftDisabledReason: null,
    });
  });

  it('offers nothing while the last run is running (Run in progress)', () => {
    const running: LastRun = { kind: 'listed', id: 'r1', status: 'running' };
    expect(cardActions(item({ runs: ['r1'] }), running, local)).toMatchObject({ confirm: false, draft: false });
  });

  it('offers nothing while a launched run is not yet listed (Run not yet listed)', () => {
    expect(cardActions(item({ runs: ['r1'] }), { kind: 'launched', id: 'r1' }, local))
      .toMatchObject({ confirm: false, draft: false });
  });

  it('offers Prêt and the drafting run again when the last run is unknown (Run still unknown)', () => {
    expect(cardActions(item({ runs: ['r1'] }), { kind: 'not-found', id: 'r1' }, local)).toEqual({
      confirm: true, draft: true, draftDisabledReason: null,
    });
  });

  it('disables the drafting run of an item without project (Item without a project)', () => {
    expect(cardActions(item({ project: null }), none, local)).toMatchObject({ draftDisabledReason: 'no-project' });
  });

  it('disables the drafting run of an item whose change name has no type (Idea captured before pack 0.11)', () => {
    expect(cardActions(item({ change: 'export-csv' }), none, local)).toMatchObject({ draft: false, draftDisabledReason: 'untyped-name' });
    expect(cardActions(item({ change: null }), none, local)).toMatchObject({ draft: false, draftDisabledReason: 'untyped-name' });
  });

  it('names the missing project first for an untyped item without project', () => {
    expect(cardActions(item({ change: 'export-csv', project: null }), none, local)).toMatchObject({ draftDisabledReason: 'no-project' });
  });

  it('offers Prêt for an item of any project: the server validates the change in its repository', () => {
    expect(cardActions(item({ project: 'gladia' }), none, local)).toMatchObject({ confirm: true });
  });

  it('offers nothing for a confirmed item (Confirmed)', () => {
    expect(cardActions(item({ status: 'ready' }), none, local)).toMatchObject({ confirm: false, draft: false });
  });

  it('withholds the drafting run outside a loopback host (Page through the cluster ingress)', () => {
    expect(cardActions(item(), none, { localWrites: false })).toMatchObject({ draft: false });
  });
});

describe('cardActions with a repository of the forge', () => {
  const repositories = repositoryDirectoryOf([
    { fullName: 'heysusan/susan-dev', owner: 'heysusan', name: 'susan-dev', private: false, archived: false, mirror: false, empty: false, project: 'susan' },
    { fullName: 'acme/web', owner: 'acme', name: 'web', private: false, archived: false, mirror: false, empty: false, project: 'gladia' },
  ]);

  it('offers Prêt and the drafting run for an owner/repo without cluster project (Repository not yet a project)', () => {
    expect(cardActions(item({ project: 'acme/api' }), none, { ...local, repositories })).toEqual({
      confirm: true,
      draft: true,
      draftDisabledReason: null,
    });
  });

  it('offers Prêt for the repository of another registered project', () => {
    expect(cardActions(item({ project: 'acme/web' }), none, { ...local, repositories }).confirm).toBe(true);
  });

  it('offers Prêt for the repository of the project of the page', () => {
    expect(cardActions(item({ project: 'heysusan/susan-dev' }), none, { ...local, repositories }).confirm).toBe(true);
  });
});
