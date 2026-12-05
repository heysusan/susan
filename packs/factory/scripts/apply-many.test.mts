// Le contrôle de flux de apply-many.yaml et de apply-many.sh, éprouvé avec awf sur un projet jetable. worktree.sh et le
// bout en bout sont remplacés par des doubles (WORKTREE_BIN, E2E_CMD) qui journalisent leurs appels dans calls.log.
// Aucun agent n'est lancé. Les tests sont ignorés quand awf ou jq ne sont pas installés.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { packEnv } from './pack-env.mts';

const available = ['awf', 'jq'].every((tool) => spawnSync(tool, ['--version'], { encoding: 'utf8' }).error === undefined);
const work = mkdtempSync(join(tmpdir(), 'apply-many-'));
const pack = packEnv();
after(() => { rmSync(work, { recursive: true, force: true }); rmSync(pack.root, { recursive: true, force: true }); });

// Les noms décident du comportement du double : bad* échoue à l'application, leaky à la vérification,
// conflict à la fusion, nocreate à la création.
const FAKE_WT = `#!/usr/bin/env bash
cmd=$1; shift
echo "worktree $cmd $*" >> calls.log
case "$cmd" in
  claim) [[ "$*" == *held* ]] && { echo "Une autre exécution d'apply-many applique déjà ce change. Attendez qu'elle se termine, ou choisissez un autre change."; echo "  change : held"; exit 1; }; true ;;
  release) true ;;
  create) [[ $1 == nocreate ]] && { echo "le worktree existe déjà"; exit 1; }; mkdir -p ".worktrees/$1/.awf/status" ;;
  run-all)
    while [[ $1 == --max-* ]]; do shift 2; done
    for c in "$@"; do
      if [[ $c == bad* ]]; then
        echo '{"change":"'$c'","done":["1.1"],"failed":{"id":"1.2","phase":"review","status":30},"status":"failed"}' > ".worktrees/$c/.awf/status/apply-change.json"
      else
        echo '{"change":"'$c'","done":["1.1","1.2"],"failed":null,"status":"done"}' > ".worktrees/$c/.awf/status/apply-change.json"
      fi
    done ;;
  verify) [[ $1 == leaky ]] && { echo "main a changé : README.md"; exit 1; }; true ;;
  merge) [[ $1 == conflict ]] && { echo "CONFLICT (content): Merge conflict in README.md"; echo "Fusion annulée, main est dans l'état d'avant."; exit 1; }; true ;;
esac
`;

function project(existing?: string): string {
  const root = existing ?? mkdtempSync(join(work, 'p-'));
  writeFileSync(join(root, 'fake-worktree'), FAKE_WT, { mode: 0o755 });
  return root;
}

interface Report {
  status: string;
  e2e: string;
  changes: Array<{ change: string; created: boolean; applied: boolean; tasks_done: string[]; failed: { id: string } | null; verified: boolean; merged: boolean; conflict: string[]; error: string | null }>;
}

function applyMany(changes: string, inputs: Record<string, string> = {}, existing?: string, env: Record<string, string> = { E2E_CMD: 'echo e2e >> calls.log' }, factory?: object) {
  const root = project(existing);
  if (factory !== undefined) {
    mkdirSync(join(root, '.awf'), { recursive: true });
    writeFileSync(join(root, '.awf', 'factory.json'), JSON.stringify(factory));
  }
  const result = spawnSync('awf', ['run', 'apply-many', '--output', 'buffered', '--input', `changes=${changes}`, ...Object.entries(inputs).flatMap(([name, value]) => ['--input', `${name}=${value}`])], {
    cwd: root,
    encoding: 'utf8',
    env: { ...process.env, ...pack.env, WORKTREE_BIN: './fake-worktree', E2E_CMD: '', ...env },
  });
  const read = (file: string) => (existsSync(join(root, file)) ? readFileSync(join(root, file), 'utf8') : '');
  const reportText = read('.awf/status/apply-many.json');
  const allCalls = read('calls.log').split('\n').filter((line) => line !== '');
  return {
    root,
    claims: allCalls.filter((line) => /^worktree (claim|release) /.test(line)),
    status: result.status,
    output: `${result.stdout}${result.stderr}`,
    calls: allCalls.filter((line) => !/^worktree (claim|release) /.test(line)),
    report: reportText === '' ? null : (JSON.parse(reportText) as Report),
  };
}

const byName = (report: Report | null, name: string) => report?.changes.find((c) => c.change === name);

test('apply-many : trois changes réussis, créés, appliqués, vérifiés, fusionnés dans l\'ordre, puis le bout en bout', { skip: !available }, () => {
  const run = applyMany('alpha beta gamma');

  assert.deepEqual(run.calls, [
    'worktree create alpha', 'worktree create beta', 'worktree create gamma',
    'worktree run-all alpha beta gamma',
    'worktree verify alpha', 'worktree verify beta', 'worktree verify gamma',
    'worktree merge alpha', 'worktree merge beta', 'worktree merge gamma',
    'e2e',
  ]);
  assert.equal(run.report?.status, 'done');
  assert.equal(run.report?.e2e, 'passed');
  assert.deepEqual(run.report?.changes.map((c) => [c.change, c.applied, c.verified, c.merged]), [['alpha', true, true, true], ['beta', true, true, true], ['gamma', true, true, true]]);
  assert.equal(run.status, 0);
});

test('apply-many : les trois réglages de parallélisme sont transmis à worktree.sh run-all, sans valeur par défaut inventée', { skip: !available }, () => {
  assert.ok(applyMany('alpha beta', { max_changes: '3' }).calls.includes('worktree run-all --max-changes 3 alpha beta'));
  assert.ok(applyMany('alpha beta', { max_changes: '3', max_tasks: '2', max_total: '4' }).calls.includes('worktree run-all --max-changes 3 --max-tasks 2 --max-total 4 alpha beta'));
  assert.ok(applyMany('alpha', { max_tasks: '2' }).calls.includes('worktree run-all --max-tasks 2 alpha'));
});

test('apply-many : l\'ancien nom max est conservé et max_changes l\'emporte', { skip: !available }, () => {
  assert.ok(applyMany('alpha beta', { max: '3' }).calls.includes('worktree run-all --max-changes 3 alpha beta'));
  assert.ok(applyMany('alpha beta', { max: '3', max_changes: '1' }).calls.includes('worktree run-all --max-changes 1 alpha beta'));
});

test('apply-many : un change dont l\'application échoue n\'est ni vérifié ni fusionné, les autres continuent', { skip: !available }, () => {
  const run = applyMany('alpha bad-one beta');

  assert.deepEqual(byName(run.report, 'bad-one'), { change: 'bad-one', created: true, applied: false, tasks_done: ['1.1'], failed: { id: '1.2', phase: 'review', status: 30 }, verified: false, merged: false, conflict: [], error: null });
  assert.ok(!run.calls.includes('worktree verify bad-one'));
  assert.ok(!run.calls.includes('worktree merge bad-one'));
  assert.deepEqual(run.calls.filter((call) => call.startsWith('worktree merge')), ['worktree merge alpha', 'worktree merge beta']);
  assert.equal(run.report?.e2e, 'passed');
  assert.equal(run.report?.status, 'failed');
  assert.notEqual(run.status, 0);
});

test('apply-many : un change qui a écrit hors de son worktree n\'est pas fusionné', { skip: !available }, () => {
  const run = applyMany('alpha leaky');

  assert.equal(byName(run.report, 'leaky')?.verified, false);
  assert.match(byName(run.report, 'leaky')?.error ?? '', /isolation : main a changé : README\.md/);
  assert.deepEqual(run.calls.filter((call) => call.startsWith('worktree merge')), ['worktree merge alpha']);
});

test('apply-many : au premier conflit la fusion s\'arrête, les suivants ne sont pas tentés, les fichiers sont nommés', { skip: !available }, () => {
  const run = applyMany('alpha conflict beta');

  assert.deepEqual(run.calls.filter((call) => call.startsWith('worktree merge')), ['worktree merge alpha', 'worktree merge conflict']);
  assert.deepEqual(byName(run.report, 'conflict')?.conflict, ['README.md']);
  assert.equal(byName(run.report, 'alpha')?.merged, true);
  assert.equal(byName(run.report, 'beta')?.merged, false);
  assert.match(byName(run.report, 'beta')?.error ?? '', /non tentée/);
  assert.equal(run.report?.status, 'failed');
});

test('apply-many : un worktree qui ne se crée pas est signalé et les autres changes continuent', { skip: !available }, () => {
  const run = applyMany('nocreate alpha');

  assert.match(byName(run.report, 'nocreate')?.error ?? '', /création du worktree : le worktree existe déjà/);
  assert.deepEqual(run.calls.filter((call) => call.startsWith('worktree run-all')), ['worktree run-all alpha']);
  assert.equal(byName(run.report, 'alpha')?.merged, true);
});

test('apply-many : sans fusion, le bout en bout n\'est pas lancé', { skip: !available }, () => {
  const run = applyMany('bad-one');

  assert.ok(!run.calls.includes('e2e'));
  assert.equal(run.report?.e2e, 'skipped');
});

test('apply-many : un outil requis introuvable arrête tout avant d\'appeler worktree.sh et le nomme', { skip: !available }, () => {
  const run = applyMany('alpha', {}, undefined, { FACTORY_REQUIRED: 'git outil-introuvable-xyz' });

  assert.deepEqual(run.calls, []);
  assert.notEqual(run.status, 0);
  assert.match(run.output, /outil-introuvable-xyz/);
});

test('apply-many : la commande de bout en bout vient de factory.json quand E2E_CMD est vide', { skip: !available }, () => {
  const run = applyMany('alpha', {}, undefined, {}, { e2e: 'echo e2e-du-projet >> calls.log', hexagons: {} });

  assert.ok(run.calls.includes('e2e-du-projet'));
  assert.equal(run.report?.e2e, 'passed');
});

test('apply-many : sans commande de bout en bout, l\'étape est sautée et le rapport le dit', { skip: !available }, () => {
  const run = applyMany('alpha', {}, undefined, {});

  assert.equal(run.report?.e2e, 'skipped');
  assert.equal(run.report?.status, 'done');
  assert.match(run.output, /Aucune commande de bout en bout/);
});

test('apply-many : un nom de change qui n\'est pas un nom valide arrête tout avant d\'appeler worktree.sh', { skip: !available }, () => {
  const run = applyMany('alpha ;touch-pwned');

  assert.deepEqual(run.calls, []);
  assert.match(run.output, /n'est pas valide/);
  assert.notEqual(run.status, 0);
});

test('apply-many : un réglage de parallélisme invalide est refusé avant tout appel à worktree.sh', { skip: !available }, () => {
  for (const [name, value] of [['max_changes', '0'], ['max', '0'], ['max_tasks', 'beaucoup'], ['max_total', '-1']] as const) {
    const run = applyMany('alpha', { [name]: value });

    assert.deepEqual(run.calls, [], name);
    assert.match(run.output, /entier à partir de 1/, name);
    assert.notEqual(run.status, 0, name);
  }
});

test('apply-many : le rapport est dans le dossier de l\'exécution, copié dans le dernier rapport, avec son identifiant', { skip: !available }, () => {
  const run = applyMany('alpha', { run_id: 'essai-1' });

  assert.equal(run.report?.status, 'done');
  assert.equal((run.report as unknown as { run_id: string }).run_id, 'essai-1');
  assert.ok(existsSync(join(run.root, '.awf/status/apply-many/essai-1/apply-many.json')));
  assert.ok(existsSync(join(run.root, '.awf/status/apply-many/essai-1/alpha.json')));
  assert.match((run.report as unknown as { e2e_note: string }).e2e_note, /autres exécutions/);
});

test('apply-many : sans identifiant donné, il est créé (horodatage et suffixe), et les phases le retrouvent', { skip: !available }, () => {
  const run = applyMany('alpha');

  const id = (run.report as unknown as { run_id: string }).run_id;
  assert.match(id, /^\d{8}T\d{6}-[0-9a-f]{6}$/);
  assert.ok(existsSync(join(run.root, '.awf/status/apply-many', id, 'apply-many.json')));
});

test('apply-many : le change est réservé avant toute création et rendu à la fin', { skip: !available }, () => {
  const run = applyMany('alpha beta', { run_id: 'essai-2' });

  assert.match(run.claims[0] ?? '', /^worktree claim --run essai-2 --pid \d+ alpha beta$/);
  assert.equal(run.claims.at(-1), 'worktree release --run essai-2 alpha beta');
});

test('apply-many : un change déjà tenu par une autre exécution arrête tout avant de créer quoi que ce soit', { skip: !available }, () => {
  const run = applyMany('alpha held', { run_id: 'essai-3' });

  assert.notEqual(run.status, 0);
  assert.deepEqual(run.calls, []);
  assert.match(run.output, /applique déjà ce change/);
  assert.match(run.output, /change : held/);
});

test('apply-many : deux exécutions dans le même dépôt gardent chacune leur rapport, le dernier écrit est copié à la racine', { skip: !available }, () => {
  const first = applyMany('alpha', { run_id: 'run-a' });
  const second = applyMany('beta', { run_id: 'run-b' }, first.root);

  assert.ok(existsSync(join(first.root, '.awf/status/apply-many/run-a/apply-many.json')));
  assert.ok(existsSync(join(first.root, '.awf/status/apply-many/run-b/apply-many.json')));
  assert.equal((second.report as unknown as { run_id: string }).run_id, 'run-b');
  assert.deepEqual(JSON.parse(readFileSync(join(first.root, '.awf/status/apply-many/run-a/apply-many.json'), 'utf8')).changes.map((c: { change: string }) => c.change), ['alpha']);
});
