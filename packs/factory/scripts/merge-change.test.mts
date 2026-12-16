// merge-change.yaml with awf on throwaway repositories: a bare remote and a workspace built as CloneScript builds it
// (git init, remote add, fetch into refs/remotes/origin, nexus.defaultBranch), so that, as in a run, the clone has no
// symbolic default ref of the remote. The tests are skipped when awf is not installed.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { packEnv } from './pack-env.mts';

const available = spawnSync('awf', ['--help'], { encoding: 'utf8' }).status === 0;
const work = mkdtempSync(join(tmpdir(), 'merge-change-'));
const pack = packEnv();
after(() => { rmSync(work, { recursive: true, force: true }); rmSync(pack.root, { recursive: true, force: true }); });

const GIT_ENV = { GIT_AUTHOR_NAME: 't', GIT_AUTHOR_EMAIL: 't@example.invalid', GIT_COMMITTER_NAME: 't', GIT_COMMITTER_EMAIL: 't@example.invalid', GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_NOSYSTEM: '1' };

function git(cwd: string, ...args: string[]): string {
  const r = spawnSync('git', args, { cwd, encoding: 'utf8', env: { ...process.env, ...GIT_ENV } });
  assert.equal(r.status, 0, `git ${args.join(' ')}: ${r.stderr}`);
  return r.stdout.trim();
}

function commit(cwd: string, file: string, content: string): string {
  mkdirSync(join(cwd, file, '..'), { recursive: true });
  writeFileSync(join(cwd, file), content);
  git(cwd, 'add', '-A');
  git(cwd, 'commit', '-q', '-m', file);
  return git(cwd, 'rev-parse', 'HEAD');
}

type Hexagon = { test?: string; deps?: string };
type Factory = { hexagons: Record<string, Hexagon & { root?: string }> };

const factoryOf = (hexagon: Hexagon): Factory => ({ hexagons: { app: { root: '.', ...hexagon } } });

// A remote whose default branch is `base`, with a change branch `change/x` that has one commit of its own and a `base`
// that moved on with `baseChange` (a file and its content). `branchFactory` and `baseFactory` replace .awf/factory.json
// in those two commits (null deletes it at `baseHead`); `mainAfter` adds a commit to the default branch after `baseHead`,
// as when it moves between the read of `base` and the clone.
function remote(hexagon: Hexagon, base = 'main', baseChange: [string, string] = ['other.txt', 'base\n'], opts: { branchFactory?: Factory; baseFactory?: Factory | null; mainAfter?: boolean } = {}) {
  const seed = mkdtempSync(join(work, 'seed-'));
  git(seed, 'init', '-q', '-b', base);
  writeFileSync(join(seed, '.gitignore'), '.awf/status/\n');
  mkdirSync(join(seed, '.awf'));
  const factory = join(seed, '.awf', 'factory.json');
  writeFileSync(factory, JSON.stringify(factoryOf(hexagon)));
  commit(seed, 'shared.txt', 'start\n');
  git(seed, 'switch', '-q', '-c', 'change/x');
  if (opts.branchFactory) writeFileSync(factory, JSON.stringify(opts.branchFactory));
  const head = commit(seed, 'shared.txt', 'change\n');
  git(seed, 'switch', '-q', base);
  if (opts.baseFactory === null) rmSync(factory);
  else if (opts.baseFactory) writeFileSync(factory, JSON.stringify(opts.baseFactory));
  const baseHead = commit(seed, baseChange[0], baseChange[1]);
  const mainHead = opts.mainAfter ? commit(seed, 'after.txt', 'after\n') : baseHead;
  const bare = join(work, `bare-${Math.random().toString(36).slice(2)}.git`);
  git(work, 'clone', '-q', '--bare', seed, bare);
  return { bare, head, baseHead, mainHead };
}

function workspace(bare: string, defaultBranch: string): string {
  const repo = mkdtempSync(join(work, 'ws-'));
  git(repo, 'init', '-q');
  git(repo, 'remote', 'add', 'origin', bare);
  git(repo, 'fetch', '-q', 'origin', '+refs/heads/*:refs/remotes/origin/*');
  git(repo, 'config', 'nexus.defaultBranch', defaultBranch);
  git(repo, 'switch', '-q', 'change/x');
  return repo;
}

function mergeChange(repo: string, expectedHead: string, base: string) {
  const r = spawnSync('awf', ['run', 'merge-change', '--output', 'buffered', '--input', 'branch=change/x', '--input', `expected_head=${expectedHead}`, '--input', `base=${base}`], {
    cwd: repo,
    encoding: 'utf8',
    // awf runs the steps with $SHELL; the runner image sets none, and awf falls back to /bin/sh (dash there).
    env: { ...process.env, ...GIT_ENV, ...pack.env, SHELL: '/bin/sh' },
  });
  return { status: r.status, output: `${r.stdout}${r.stderr}`, branch: git(repo, 'rev-parse', 'change/x'), clean: git(repo, 'status', '--porcelain') === '' };
}

test('merge-change: branch behind main, green test, merge commit with both parents', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'test -f other.txt' });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.equal(run.status, 0, run.output);
  assert.equal(git(repo, 'branch', '--show-current'), 'change/x');
  assert.equal(git(repo, 'rev-parse', 'HEAD^1'), head);
  assert.equal(git(repo, 'rev-parse', 'HEAD^2'), baseHead);
});

test('merge-change: default branch trunk, no main', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' }, 'trunk');
  const repo = workspace(bare, 'trunk');
  const run = mergeChange(repo, head, baseHead);

  assert.equal(run.status, 0, run.output);
  assert.equal(git(repo, 'rev-parse', 'HEAD^1'), head);
  assert.equal(git(repo, 'rev-parse', 'HEAD^2'), baseHead);
});

test('merge-change: wrong expected_head fails at head, no commit', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, baseHead, baseHead);

  assert.notEqual(run.status, 0);
  assert.match(run.output, /^head: failed$/m);
  assert.equal(run.branch, head);
});

test('merge-change: conflict prints the path, aborts, leaves a clean tree', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' }, 'main', ['shared.txt', 'main\n']);
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0);
  assert.match(run.output, /^merge: failed$/m);
  assert.match(run.output, /shared\.txt/);
  assert.equal(run.branch, head);
  assert.equal(git(repo, 'branch', '--show-current'), 'change/x');
  assert.ok(run.clean, git(repo, 'status', '--porcelain'));
});

test('merge-change: red test resets the branch to expected_head', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'echo test-ran; false' });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0);
  assert.match(run.output, /^test: failed$/m);
  assert.match(run.output, /test-ran/);
  assert.equal(run.branch, head);
  assert.equal(git(repo, 'branch', '--show-current'), 'change/x');
});

test('merge-change: failing deps resets the branch and does not run the test', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ deps: 'echo deps-ran; false', test: 'echo test-ran' });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0);
  assert.match(run.output, /deps-ran/);
  assert.match(run.output, /^test: failed$/m);
  assert.doesNotMatch(run.output, /test-ran/);
  assert.equal(run.branch, head);
});

test('merge-change: test command changed in the branch, the command of base runs', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' }, 'main', ['other.txt', 'base\n'], {
    branchFactory: factoryOf({ test: 'true' }),
    baseFactory: factoryOf({ test: 'echo base-test-ran; false' }),
  });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0);
  assert.match(run.output, /^test: failed$/m);
  assert.match(run.output, /base-test-ran/);
  assert.equal(run.branch, head);
});

test('merge-change: main moved after base, the merge takes base', { skip: !available }, () => {
  const { bare, head, baseHead, mainHead } = remote({ test: 'true' }, 'main', ['other.txt', 'base\n'], { mainAfter: true });
  assert.notEqual(mainHead, baseHead);
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.equal(run.status, 0, run.output);
  assert.equal(git(repo, 'rev-parse', 'HEAD^1'), head);
  assert.equal(git(repo, 'rev-parse', 'HEAD^2'), baseHead);
});

test('merge-change: no .awf/factory.json at base fails at test', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' }, 'main', ['other.txt', 'base\n'], { baseFactory: null });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0, run.output);
  assert.match(run.output, /^test: failed$/m);
  assert.equal(run.branch, head);
});

test('merge-change: hexagon without test at base fails at test', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'true' }, 'main', ['other.txt', 'base\n'], { baseFactory: factoryOf({ deps: 'true' }) });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0, run.output);
  assert.match(run.output, /^test: failed$/m);
  assert.equal(run.branch, head);
});

// A run lost while its tests run leaves its clone as it stands, and the workspace pushes the current branch then: the
// merge is tested on a detached HEAD, and the branch only moves once every hexagon passed.
test('merge-change: the tests run on a detached HEAD while the branch stays at expected_head', { skip: !available }, () => {
  const seen = mkdtempSync(join(work, 'seen-'));
  const { bare, head, baseHead } = remote({ test: `git rev-parse change/x > ${seen}/branch; git symbolic-ref -q HEAD > ${seen}/head || echo detached > ${seen}/head` });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.equal(run.status, 0, run.output);
  assert.equal(readFileSync(join(seen, 'branch'), 'utf8').trim(), head);
  assert.equal(readFileSync(join(seen, 'head'), 'utf8').trim(), 'detached');
  assert.equal(git(repo, 'branch', '--show-current'), 'change/x');
  assert.equal(git(repo, 'rev-parse', 'HEAD^1'), head);
});

test('merge-change: a red test that left changes ends clean on the branch at expected_head', { skip: !available }, () => {
  const { bare, head, baseHead } = remote({ test: 'echo left > shared.txt; echo junk > junk.txt; false' });
  const repo = workspace(bare, 'main');
  const run = mergeChange(repo, head, baseHead);

  assert.notEqual(run.status, 0);
  assert.equal(git(repo, 'branch', '--show-current'), 'change/x');
  assert.equal(run.branch, head);
  assert.equal(git(repo, 'status', '--porcelain', '--untracked-files=no'), '');
});
