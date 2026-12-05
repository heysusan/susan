// worktree.sh éprouvé sur un vrai dépôt git jetable. Le lanceur d'agents (awf) est remplacé par un double (AWF_BIN)
// qui journalise ses appels et écrit des fichiers dans le dossier où il tourne. Aucun agent n'est lancé.
// Les tests sont ignorés quand git ou jq manque.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const available = ['git', 'jq'].every((tool) => spawnSync(tool, ['--version'], { encoding: 'utf8' }).error === undefined);
const SCRIPT = join(dirname(fileURLToPath(import.meta.url)), 'worktree.sh');
const work = mkdtempSync(join(tmpdir(), 'worktree-'));
after(() => rmSync(work, { recursive: true, force: true }));

const git = (cwd: string, ...args: string[]) => spawnSync('git', args, { cwd, encoding: 'utf8' });

// Double d'awf : journalise « début/fin <cwd> <arguments> » avec l'heure, attend FAKE_HOLD secondes, puis agit selon
// la commande. apply-task écrit un fichier propre à la tâche (ou le fichier partagé si FAKE_SHARED), apply-change
// écrit un fichier propre au change.
const FAKE_AWF = `#!/usr/bin/env bash
log=\${FAKE_LOG:-/dev/null}
echo "start $(date +%s%N) $(pwd) $*" >> "$log"
sleep "\${FAKE_HOLD:-0}"
while [[ $# -gt 0 ]]; do case $1 in --input) kv=$2; eval "\${kv%%=*}_in=\\"\${kv#*=}\\""; shift 2;; *) shift;; esac; done
if [[ -n \${task_in:-} ]]; then
  if [[ -n \${FAKE_SHARED:-} ]]; then echo "task $task_in" > shared.txt; else echo "task $task_in" > "task-$task_in.txt"; fi
  [[ " \${FAKE_FAIL:-} " == *" $task_in "* ]] && exit 1
elif [[ -n \${change_in:-} ]]; then
  echo "change $change_in" > "change-$change_in.txt"
fi
echo "end $(date +%s%N) $(pwd)" >> "$log"
`;

function repo(): string {
  const root = mkdtempSync(join(work, 'r-'));
  git(root, 'init', '-q', '-b', 'main');
  git(root, 'config', 'user.email', 'essai@example.test');
  git(root, 'config', 'user.name', 'Essai');
  writeFileSync(join(root, 'a.txt'), 'un\ndeux\ntrois\n');
  writeFileSync(join(root, '.gitignore'), '.worktrees/\n.awf/status/\nfake-awf\ncalls.log\n');
  git(root, 'add', '-A');
  git(root, 'commit', '-q', '-m', 'départ');
  writeFileSync(join(root, 'fake-awf'), FAKE_AWF, { mode: 0o755 });
  return root;
}

function wt(root: string, args: string[], env: Record<string, string> = {}) {
  const result = spawnSync('bash', [SCRIPT, ...args], { cwd: root, encoding: 'utf8', env: { ...process.env, AWF_BIN: join(root, 'fake-awf'), FAKE_LOG: join(root, 'calls.log'), ...env } });
  return { status: result.status, out: `${result.stdout}${result.stderr}` };
}

const calls = (root: string) => (existsSync(join(root, 'calls.log')) ? readFileSync(join(root, 'calls.log'), 'utf8').split('\n').filter((l) => l !== '') : []);

test('create : un worktree et une branche change/<nom> issus de la branche courante', { skip: !available }, () => {
  const root = repo();
  const { status } = wt(root, ['create', 'alpha']);

  assert.equal(status, 0);
  assert.ok(existsSync(join(root, '.worktrees', 'alpha', 'a.txt')));
  assert.equal(git(join(root, '.worktrees', 'alpha'), 'rev-parse', '--abbrev-ref', 'HEAD').stdout.trim(), 'change/alpha');
});

test('create : le worktree d\'un change conservé après un échec est repris, son travail intact, son état de départ renouvelé', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  writeFileSync(join(root, '.worktrees', 'alpha', 'reste.txt'), 'travail en cours\n');
  writeFileSync(join(root, 'autre.txt'), 'fusionné depuis un autre change\n');
  git(root, 'add', 'autre.txt');
  git(root, 'commit', '-q', '-m', 'autre');
  const again = wt(root, ['create', 'alpha']);

  assert.equal(again.status, 0);
  assert.match(again.out, /repris/);
  assert.equal(readFileSync(join(root, '.worktrees', 'alpha', 'reste.txt'), 'utf8'), 'travail en cours\n');
  writeFileSync(join(root, 'bruit.txt'), 'x');
  rmSync(join(root, 'bruit.txt'));
  assert.equal(wt(root, ['verify', 'alpha']).status, 0);
});

test('create : un dossier qui n\'est pas le worktree du change, un nom invalide ou un dossier hors dépôt sont refusés', { skip: !available }, () => {
  const root = repo();
  mkdirSync(join(root, '.worktrees', 'alpha'), { recursive: true });
  const again = wt(root, ['create', 'alpha']);
  assert.notEqual(again.status, 0);
  assert.match(again.out, /existe déjà/);

  const invalid = wt(root, ['create', '../evil']);
  assert.equal(invalid.status, 2);
  assert.match(invalid.out, /n'est pas valide/);

  const outside = mkdtempSync(join(work, 'nogit-'));
  const bare = wt(outside, ['create', 'alpha']);
  assert.notEqual(bare.status, 0);
  assert.match(bare.out, /dépôt git/);
});

test('settings : défauts 2/1/3, puis variables, puis factory.json, puis options', { skip: !available }, () => {
  const root = repo();
  const read = (args: string[], env: Record<string, string> = {}) => JSON.parse(wt(root, ['settings', ...args], env).out) as Record<string, number>;

  assert.deepEqual(read([]), { max_changes: 2, max_tasks: 1, max_total: 3 });
  assert.deepEqual(read([], { FACTORY_MAX_TASKS: '4' }), { max_changes: 2, max_tasks: 4, max_total: 3 });

  mkdirSync(join(root, '.awf'), { recursive: true });
  writeFileSync(join(root, '.awf', 'factory.json'), JSON.stringify({ max_tasks: 5, hexagons: {} }));
  assert.equal(read([], { FACTORY_MAX_TASKS: '4' }).max_tasks, 5);
  assert.equal(read(['--max-tasks', '6'], { FACTORY_MAX_TASKS: '4' }).max_tasks, 6);
});

test('settings : une valeur qui n\'est pas un entier à partir de 1 est refusée (code 2)', { skip: !available }, () => {
  const root = repo();
  const { status, out } = wt(root, ['settings', '--max-total', '0']);

  assert.equal(status, 2);
  assert.match(out, /n'est pas valide/);
});

test('claim : un change tenu par une exécution vivante est refusé, avec le nom de l\'exécution', { skip: !available }, () => {
  const root = repo();
  assert.equal(wt(root, ['claim', '--run', 'r1', '--pid', String(process.pid), 'alpha', 'beta']).status, 0);

  const other = wt(root, ['claim', '--run', 'r2', '--pid', String(process.pid), 'beta', 'gamma']);
  assert.notEqual(other.status, 0);
  assert.match(other.out, /beta/);
  assert.match(other.out, /r1/);
  // Tout ou rien : gamma n'a pas été pris.
  assert.equal(wt(root, ['claim', '--run', 'r3', '--pid', String(process.pid), 'gamma']).status, 0);
});

test('claim : la réservation d\'un lanceur mort est reprise, release la libère', { skip: !available }, () => {
  const root = repo();
  const dead = spawnSync('bash', ['-c', 'echo $$'], { encoding: 'utf8' }).stdout.trim();
  assert.equal(wt(root, ['claim', '--run', 'r1', '--pid', dead, 'alpha']).status, 0);
  assert.equal(wt(root, ['claim', '--run', 'r2', '--pid', String(process.pid), 'alpha']).status, 0);

  assert.equal(wt(root, ['release', '--run', 'r2', 'alpha']).status, 0);
  assert.equal(wt(root, ['claim', '--run', 'r3', '--pid', String(process.pid), 'alpha']).status, 0);
});

test('run-all : au plus max-changes à la fois, chacun dans son worktree, avec apply-change', { skip: !available }, () => {
  const root = repo();
  for (const name of ['alpha', 'beta', 'gamma']) wt(root, ['create', name]);
  const { status } = wt(root, ['run-all', '--max-changes', '2', 'alpha', 'beta', 'gamma'], { FAKE_HOLD: '1' });
  assert.equal(status, 0);

  const events = calls(root).map((line) => line.split(' '));
  assert.equal(events.filter((e) => e[0] === 'start').length, 3);
  // Chevauchement maximal : on rejoue début/fin par ordre de temps.
  const timeline = events.filter((e) => e[0] === 'start' || e[0] === 'end').map((e) => ({ at: BigInt(e[1] ?? '0'), delta: e[0] === 'start' ? 1 : -1 })).sort((x, y) => (x.at < y.at ? -1 : x.at > y.at ? 1 : y.delta - x.delta));
  let running = 0;
  let peak = 0;
  for (const event of timeline) {
    running += event.delta;
    peak = Math.max(peak, running);
  }
  assert.equal(peak, 2);
  assert.ok(events.some((e) => e[0] === 'start' && e[2]?.endsWith(join('.worktrees', 'beta')) && e.includes('apply-change') && e.includes('change=beta')));
});

test('run-tasks : une tâche par sous-worktree, fusionnée dans le worktree du change, rapport écrit', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  const { status } = wt(root, ['run-tasks', 'alpha', '--max-tasks', '2', '--max-total', '2', '1.1', '1.2']);
  assert.equal(status, 0);

  const change = join(root, '.worktrees', 'alpha');
  assert.ok(existsSync(join(change, 'task-1.1.txt')));
  assert.ok(existsSync(join(change, 'task-1.2.txt')));
  const report = JSON.parse(readFileSync(join(change, '.awf', 'status', 'run-tasks.json'), 'utf8')) as { status: string; tasks: Record<string, { status: string; merged: boolean }> };
  assert.equal(report.status, 'done');
  assert.deepEqual(report.tasks['1.1'], { status: 'done', merged: true });
  // Les sous-worktrees sont supprimés après fusion.
  assert.equal(existsSync(join(root, '.worktrees', 'alpha--1.1')), false);
});

test('run-tasks : une tâche en échec n\'est pas fusionnée et garde son sous-worktree ; un conflit est signalé', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  const failed = wt(root, ['run-tasks', 'alpha', '1.1', '1.2'], { FAKE_FAIL: '1.2' });
  assert.notEqual(failed.status, 0);
  const change = join(root, '.worktrees', 'alpha');
  const report = JSON.parse(readFileSync(join(change, '.awf', 'status', 'run-tasks.json'), 'utf8')) as { status: string; tasks: Record<string, { status: string; merged: boolean }> };
  assert.equal(report.status, 'failed');
  assert.deepEqual(report.tasks['1.2'], { status: 'failed', merged: false });
  assert.ok(existsSync(join(root, '.worktrees', 'alpha--1.2')));

  const root2 = repo();
  wt(root2, ['create', 'alpha']);
  const conflict = wt(root2, ['run-tasks', 'alpha', '--max-tasks', '2', '--max-total', '2', '1.1', '1.2'], { FAKE_SHARED: '1', FAKE_HOLD: '1' });
  const report2 = JSON.parse(readFileSync(join(root2, '.worktrees', 'alpha', '.awf', 'status', 'run-tasks.json'), 'utf8')) as { tasks: Record<string, { status: string; merged: boolean }> };
  assert.notEqual(conflict.status, 0);
  assert.equal(Object.values(report2.tasks).filter((t) => t.merged).length, 1);
  assert.equal(git(join(root2, '.worktrees', 'alpha'), 'status', '--porcelain', '--untracked-files=no').stdout.trim(), '');
});

test('verify : le dépôt principal doit être resté tel que create l\'a trouvé', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  assert.equal(wt(root, ['verify', 'alpha']).status, 0);

  writeFileSync(join(root, 'stray.txt'), 'écrit hors du worktree\n');
  const leaked = wt(root, ['verify', 'alpha']);
  assert.notEqual(leaked.status, 0);
  assert.match(leaked.out, /stray\.txt/);
});

test('merge : le change est fusionné dans la branche principale, puis son worktree et sa branche disparaissent', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  writeFileSync(join(root, '.worktrees', 'alpha', 'nouveau.txt'), 'du change\n');
  const { status } = wt(root, ['merge', 'alpha']);

  assert.equal(status, 0);
  assert.equal(readFileSync(join(root, 'nouveau.txt'), 'utf8'), 'du change\n');
  assert.equal(existsSync(join(root, '.worktrees', 'alpha')), false);
  assert.equal(git(root, 'branch', '--list', 'change/alpha').stdout.trim(), '');
});

test('merge : un conflit annule la fusion, laisse le dépôt propre et nomme les fichiers', { skip: !available }, () => {
  const root = repo();
  wt(root, ['create', 'alpha']);
  writeFileSync(join(root, '.worktrees', 'alpha', 'a.txt'), 'un\nDEUX du change\ntrois\n');
  writeFileSync(join(root, 'a.txt'), 'un\nDEUX de main\ntrois\n');
  git(root, 'commit', '-q', '-am', 'main change a.txt');
  const { status, out } = wt(root, ['merge', 'alpha']);

  assert.notEqual(status, 0);
  assert.match(out, /conflit/i);
  assert.match(out, /a\.txt/);
  assert.equal(git(root, 'status', '--porcelain', '--untracked-files=no').stdout.trim(), '');
  assert.equal(existsSync(join(root, '.git', 'MERGE_HEAD')), false);
  assert.ok(existsSync(join(root, '.worktrees', 'alpha')));
});
