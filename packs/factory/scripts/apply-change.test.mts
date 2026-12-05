// Le contrôle de flux de apply-change.yaml, éprouvé avec awf sur un projet jetable. Les vrais tdd-slice et free-task
// (qui lancent des agents) sont remplacés par des doubles qui journalisent leurs entrées et échouent à la demande.
// Les tests sont ignorés quand awf n'est pas installé.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { packEnv } from './pack-env.mts';

const AWF = spawnSync('awf', ['--help'], { encoding: 'utf8' });
const available = AWF.status === 0;
const work = mkdtempSync(join(tmpdir(), 'apply-change-'));
const pack = packEnv();
after(() => { rmSync(work, { recursive: true, force: true }); rmSync(pack.root, { recursive: true, force: true }); });

const STUB = (name: string, extra: string) => `name: ${name}
version: "0.0.1"
inputs:
  - name: change
    type: string
    required: true
  - name: slice
    type: string
    required: true
  - name: hexagon
    type: string
    required: true
  - name: agent
    type: string
    default: claude
states:
  initial: run
  run:
    type: step
    command: |
      printf '%s|%s|%s\\n' '${name}' '{{.inputs.hexagon}}' '{{.inputs.slice}}' >> calls.log
      ${extra}
    on_success: done
    on_failure: {message: "double en échec", status: 20}
  done:
    type: terminal
    status: success
`;

const FAIL_ON_ECHEC = 'case \'{{.inputs.slice}}\' in *ECHEC*) printf \'{"phase":"review","hexagon":"{{.inputs.hexagon}}","code":30,"message":"revue en échec"}\\n\' > .awf/status/tdd-slice.json; exit 1;; esac';

// worktree.sh remplacé : settings rend les réglages résolus (priorité à l'option, puis FACTORY_MAX_*, puis les défauts) ; run-tasks
// journalise ses arguments et simule les sous-worktrees : les tâches dont le numéro est dans WORKTREE_FAIL échouent, les
// autres sont cochées dans tasks.md (la fusion des sous-branches) et le rapport .awf/status/run-tasks.json est écrit.
const FAKE_WT = `#!/usr/bin/env bash
cmd=$1; shift
echo "worktree $cmd $*" >> worktree.log
case "$cmd" in
  settings)
    t=\${FACTORY_MAX_TASKS:-1}; g=\${FACTORY_MAX_TOTAL:-3}
    while [[ $# -gt 0 ]]; do
      case "$1" in --max-tasks) t=$2 ;; --max-total) g=$2 ;; esac
      shift 2
    done
    for v in "$t" "$g"; do [[ $v =~ ^[1-9][0-9]*$ ]] || { echo "Le réglage « $v » n'est pas valide : donnez un entier à partir de 1." >&2; exit 2; }; done
    echo "{\\"max_changes\\":2,\\"max_tasks\\":$t,\\"max_total\\":$g}" ;;
  run-tasks)
    change=$1; shift 1
    while [[ $1 == --max-* ]]; do shift 2; done
    ok=true; json=""
    for id in "$@"; do
      if [[ " \${WORKTREE_FAIL:-} " == *" $id "* ]]; then json+="\\"$id\\":{\\"status\\":\\"failed\\",\\"merged\\":false},"; ok=false
      else
        sed -i "s/^- \\[ \\] $id /- [x] $id /" "openspec/changes/$change/tasks.md"
        json+="\\"$id\\":{\\"status\\":\\"done\\",\\"merged\\":true},"
      fi
    done
    mkdir -p .awf/status
    echo "{\\"tasks\\":{\${json%,}},\\"status\\":\\"$([[ $ok == true ]] && echo done || echo failed)\\"}" > .awf/status/run-tasks.json
    [[ $ok == true ]] ;;
esac
`;

// Réglages du projet d'essai : deux hexagones reconnus par leurs motifs (les commandes sont remplacées par TDD_*_CMD).
const FACTORY = {
  hexagons: {
    api: { root: 'api', match: '\\bapi\\b|api/|\\bport\\b|adaptateur|dépôt|composer|dbal', group_match: '\\bapi\\b|socle|couche', test: 'true', review: 'true' },
    pwa: { root: 'pwa', match: '\\bpwa\\b|pwa/|composant|panneau|vitest', group_match: '\\bpwa\\b|rendu', test: 'true', review: 'true' },
  },
};

function project(tasks: string): string {
  const root = mkdtempSync(join(work, 'p-'));
  mkdirSync(join(root, '.awf'), { recursive: true });
  writeFileSync(join(root, '.awf', 'factory.json'), JSON.stringify(FACTORY));
  mkdirSync(join(root, '.awf', 'workflows'), { recursive: true });
  mkdirSync(join(root, 'openspec', 'changes', 'demo'), { recursive: true });
  writeFileSync(join(root, 'fake-worktree'), FAKE_WT, { mode: 0o755 });
  writeFileSync(join(root, '.awf', 'workflows', 'tdd-slice.yaml'), STUB('tdd-slice', FAIL_ON_ECHEC));
  writeFileSync(join(root, '.awf', 'workflows', 'free-task.yaml'), STUB('free-task', FAIL_ON_ECHEC));
  writeFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), tasks);
  return root;
}

function apply(root: string, inputs: Record<string, string> = {}, env: Record<string, string> = {}) {
  const result = spawnSync('awf', ['run', 'apply-change', '--output', 'buffered', '--input', 'change=demo', ...Object.entries(inputs).flatMap(([name, value]) => ['--input', `${name}=${value}`])], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, ...pack.env, TDD_REVIEW_CMD: 'true', WORKTREE_BIN: './fake-worktree', ...env },
  });
  const read = (file: string) => (existsSync(join(root, file)) ? readFileSync(join(root, file), 'utf8') : '');
  return {
    status: result.status,
    output: `${result.stdout}${result.stderr}`,
    calls: read('calls.log').split('\n').filter((line) => line !== ''),
    worktree: read('worktree.log').split('\n').filter((line) => line !== ''),
    tasks: read('openspec/changes/demo/tasks.md'),
    report: JSON.parse(read('.awf/status/apply-change.json') || 'null') as { change: string; done: string[]; failed: { id: string; phase: string | null; status: number | null } | null; status: string } | null,
  };
}

const TASKS = `## 1. Socle de l'API

- [ ] 1.1 Dépôt \`SampleRepository\` en DBAL
- [ ] 1.2 REVIEW du socle
- [ ] 1.3 Dépôt \`GameRepository\` ECHEC en DBAL

## 2. Conformité

- [ ] 2.1 README : parcours
`;

test('apply-change : une tranche, une tâche manuelle, une REVIEW, dans l\'ordre, tout est coché', { skip: !available }, () => {
  const root = project(TASKS.replace(' ECHEC', ''));
  const run = apply(root);

  assert.deepEqual(run.calls, ['tdd-slice|api|1.1 Dépôt `SampleRepository` en DBAL', 'tdd-slice|api|1.3 Dépôt `GameRepository` en DBAL', 'free-task|docs|2.1 README : parcours']);
  assert.equal(run.tasks.split('\n').filter((line) => line.startsWith('- [ ]')).length, 0);
  assert.deepEqual(run.report, { change: 'demo', done: ['1.1', '1.3', '2.1'], failed: null, status: 'done' });
  assert.equal(run.status, 0);
});

test('apply-change : s\'arrête à la première tâche en échec, ne la coche pas et nomme la phase', { skip: !available }, () => {
  const root = project(TASKS);
  const run = apply(root);

  assert.deepEqual(run.calls.map((call) => call.split('|')[0]), ['tdd-slice', 'tdd-slice']);
  assert.match(run.tasks, /- \[x\] 1\.1 /);
  assert.match(run.tasks, /- \[ \] 1\.3 /);
  assert.match(run.tasks, /- \[ \] 1\.2 REVIEW/);
  assert.match(run.tasks, /- \[ \] 2\.1 /);
  assert.deepEqual(run.report, { change: 'demo', done: ['1.1'], failed: { id: '1.3', phase: 'review', status: 30 }, status: 'failed' });
  assert.notEqual(run.status, 0);
});

test('apply-change : une relance repart de la première tâche ouverte', { skip: !available }, () => {
  const root = project(TASKS);
  apply(root);
  writeFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8').replace(' ECHEC', ''));
  rmSync(join(root, 'calls.log'));

  const run = apply(root);

  assert.deepEqual(run.calls.map((call) => call.split('|')[2]?.slice(0, 3)), ['1.3', '2.1']);
  assert.deepEqual(run.report?.done, ['1.3', '2.1']);
  assert.equal(run.report?.status, 'done');
});

test('apply-change : une REVIEW seule est cochée par la revue finale de l\'hexagone', { skip: !available }, () => {
  const root = project('## 1. Reste\n\n- [ ] 1.1 REVIEW de `pwa/` aux seuils\n');
  const run = apply(root);

  assert.deepEqual(run.calls, []);
  assert.match(run.tasks, /- \[x\] 1\.1 REVIEW/);
  assert.equal(run.report?.status, 'done');
});

test('apply-change : une revue finale en échec laisse les REVIEW ouvertes et le dit', { skip: !available }, () => {
  const root = project('## 1. Socle de l\'API\n\n- [ ] 1.1 Dépôt `A` en DBAL\n- [ ] 1.2 REVIEW du socle\n');
  const result = spawnSync('awf', ['run', 'apply-change', '--output', 'buffered', '--input', 'change=demo'], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, ...pack.env, WORKTREE_BIN: './fake-worktree', TDD_REVIEW_CMD: 'echo "src/A.php:3 erreur"; exit 1' },
  });
  const tasks = readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8');
  const report = JSON.parse(readFileSync(join(root, '.awf', 'status', 'apply-change.json'), 'utf8')) as { failed: { id: string; phase: string; status: number }; status: string };

  assert.notEqual(result.status, 0);
  assert.match(tasks, /- \[x\] 1\.1 /);
  assert.match(tasks, /- \[ \] 1\.2 REVIEW/);
  assert.deepEqual(report, { ...report, status: 'failed', failed: { id: 'revue-finale', phase: 'review', status: 30 } });
});

const PARALLEL = `## 1. Socle de l'API

- [ ] 1.1 Dépôt \`A\` en DBAL

## 2. Rendu (parallèle)

- [ ] 2.1 Composant \`pwa/\` A
- [ ] 2.2 Composant \`pwa/\` B
- [ ] 2.3 Composant \`pwa/\` C

## 3. Conformité

- [ ] 3.1 README : parcours
`;

const sliceCalls = (calls: string[]) => calls;
const wtCalls = (worktree: string[]) => worktree.filter((call) => call.startsWith('worktree run-tasks'));

test('apply-change : groupe (parallèle) avec max_tasks par défaut, tout est séquentiel, run-tasks n\'est pas appelé', { skip: !available }, () => {
  const run = apply(project(PARALLEL));

  assert.deepEqual(wtCalls(run.worktree), []);
  assert.deepEqual(sliceCalls(run.calls).map((call) => call.split('|')[2]?.slice(0, 3)), ['1.1', '2.1', '2.2', '2.3', '3.1']);
  assert.deepEqual(run.report, { change: 'demo', done: ['1.1', '2.1', '2.2', '2.3', '3.1'], failed: null, status: 'done' });
});

test('apply-change : max_tasks 2, le groupe marqué part en un appel à worktree.sh run-tasks avec les bons numéros et les réglages', { skip: !available }, () => {
  const run = apply(project(PARALLEL), { max_tasks: '2', max_total: '4' });

  assert.deepEqual(wtCalls(run.worktree), ['worktree run-tasks demo --max-tasks 2 --max-total 4 2.1 2.2 2.3']);
  assert.deepEqual(sliceCalls(run.calls).map((call) => call.split('|')[2]?.slice(0, 3)), ['1.1', '3.1']);
  assert.deepEqual(run.report, { change: 'demo', done: ['1.1', '2.1', '2.2', '2.3', '3.1'], failed: null, status: 'done' });
  assert.equal(run.tasks.split('\n').filter((line) => line.startsWith('- [ ]')).length, 0);
  assert.equal(run.status, 0);
});

test('apply-change : un groupe sans marqueur reste séquentiel même avec max_tasks 3', { skip: !available }, () => {
  const run = apply(project(PARALLEL.replace(' (parallèle)', '')), { max_tasks: '3' });

  assert.deepEqual(wtCalls(run.worktree), []);
  assert.equal(run.report?.status, 'done');
});

test('apply-change : les réglages viennent de l\'environnement quand les entrées sont vides', { skip: !available }, () => {
  const run = apply(project(PARALLEL), {}, { FACTORY_MAX_TASKS: '3', FACTORY_MAX_TOTAL: '5' });

  assert.deepEqual(wtCalls(run.worktree), ['worktree run-tasks demo --max-tasks 3 --max-total 5 2.1 2.2 2.3']);
});

test('apply-change : une valeur de réglage invalide arrête tout avant la première tâche', { skip: !available }, () => {
  const run = apply(project(PARALLEL), { max_tasks: '0' });

  assert.deepEqual(sliceCalls(run.calls), []);
  assert.deepEqual(wtCalls(run.worktree), []);
  assert.match(run.output, /entier à partir de 1/);
  assert.notEqual(run.status, 0);
});

test('apply-change : une tâche d\'un lot parallèle échoue, les autres sont fusionnées et cochées, le rapport nomme la tâche en échec', { skip: !available }, () => {
  const run = apply(project(PARALLEL), { max_tasks: '2' }, { WORKTREE_FAIL: '2.2' });

  assert.match(run.tasks, /- \[x\] 2\.1 /);
  assert.match(run.tasks, /- \[ \] 2\.2 /);
  assert.match(run.tasks, /- \[x\] 2\.3 /);
  assert.match(run.tasks, /- \[ \] 3\.1 /);
  assert.deepEqual(sliceCalls(run.calls).map((call) => call.split('|')[2]?.slice(0, 3)), ['1.1']);
  assert.deepEqual(run.report, { change: 'demo', done: ['1.1', '2.1', '2.3'], failed: { id: '2.2', phase: 'parallel', status: null }, status: 'failed' });
  assert.notEqual(run.status, 0);
});

test('apply-change : reprise après l\'échec d\'un lot parallèle, la tâche seule repart en séquentiel, puis la suite', { skip: !available }, () => {
  const root = project(PARALLEL);
  apply(root, { max_tasks: '2' }, { WORKTREE_FAIL: '2.2' });
  rmSync(join(root, 'calls.log'));
  rmSync(join(root, 'worktree.log'));

  const run = apply(root, { max_tasks: '2' });

  assert.deepEqual(wtCalls(run.worktree), []);
  assert.deepEqual(sliceCalls(run.calls).map((call) => call.split('|')[2]?.slice(0, 3)), ['2.2', '3.1']);
  assert.deepEqual(run.report, { change: 'demo', done: ['2.2', '3.1'], failed: null, status: 'done' });
});

test('apply-change : un échec séquentiel avant le lot parallèle empêche run-tasks', { skip: !available }, () => {
  const run = apply(project(PARALLEL.replace('Dépôt `A` en DBAL', 'Dépôt `A` ECHEC en DBAL')), { max_tasks: '2' });

  assert.deepEqual(wtCalls(run.worktree), []);
  assert.deepEqual(run.report?.failed, { id: '1.1', phase: 'review', status: 30 });
});

test('apply-task : une tranche passe par tdd-slice et est cochée dans le dossier courant, une REVIEW est sautée', { skip: !available }, () => {
  const root = project(PARALLEL.replace('3.1 README', '3.1 REVIEW du socle'));
  const run = (task: string) => spawnSync('awf', ['run', 'apply-task', '--output', 'buffered', '--input', 'change=demo', '--input', `task=${task}`], { cwd: root, encoding: 'utf8', env: { ...process.env, ...pack.env, TDD_REVIEW_CMD: 'true' } });
  const report = () => JSON.parse(readFileSync(join(root, '.awf', 'status', 'apply-task.json'), 'utf8')) as { task: string; status: string; failed: unknown };
  const tasks = () => readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8');

  assert.equal(run('2.1').status, 0);
  assert.deepEqual(report(), { change: 'demo', task: '2.1', status: 'done', failed: null });
  assert.match(tasks(), /- \[x\] 2\.1 /);
  assert.match(readFileSync(join(root, 'calls.log'), 'utf8'), /tdd-slice\|pwa\|2\.1 /);

  assert.equal(run('3.1').status, 0);
  assert.equal(report().status, 'skipped');
  assert.match(tasks(), /- \[ \] 3\.1 REVIEW/);
});

test('apply-task : une porte en échec laisse la tâche ouverte et nomme la phase', { skip: !available }, () => {
  const root = project(PARALLEL.replace('Composant `pwa/` B', 'Composant `pwa/` ECHEC B'));
  const result = spawnSync('awf', ['run', 'apply-task', '--output', 'buffered', '--input', 'change=demo', '--input', 'task=2.2'], { cwd: root, encoding: 'utf8', env: { ...process.env, ...pack.env, TDD_REVIEW_CMD: 'true' } });

  assert.notEqual(result.status, 0);
  assert.match(readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8'), /- \[ \] 2\.2 /);
  assert.deepEqual(JSON.parse(readFileSync(join(root, '.awf', 'status', 'apply-task.json'), 'utf8')), { change: 'demo', task: '2.2', status: 'failed', failed: { phase: 'review', status: 30 } });
});

test('apply-task : une tâche manuelle passe par free-task', { skip: !available }, () => {
  const root = project(PARALLEL);
  const result = spawnSync('awf', ['run', 'apply-task', '--output', 'buffered', '--input', 'change=demo', '--input', 'task=3.1'], { cwd: root, encoding: 'utf8', env: { ...process.env, ...pack.env, TDD_REVIEW_CMD: 'true' } });

  assert.equal(result.status, 0);
  assert.match(readFileSync(join(root, 'calls.log'), 'utf8'), /free-task\|docs\|3\.1 /);
});
