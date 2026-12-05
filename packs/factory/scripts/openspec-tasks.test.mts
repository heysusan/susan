import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { batches, checkTask, classify, FactoryConfigInvalid, InvalidMaxTasks, loadHexagons, isParallelGroup, openTasks, TaskNotOpen } from './openspec-tasks.mts';

const SCRIPTS = dirname(fileURLToPath(import.meta.url));
const LAUNCHER = join(SCRIPTS, 'openspec-tasks.sh');
const work = mkdtempSync(join(tmpdir(), 'openspec-tasks-'));
after(() => rmSync(work, { recursive: true, force: true }));

const SAMPLE = `Chaque tâche suit RED, GREEN, REVIEW.

## 1. Socle de l'API

- [x] 1.1 \`Money\` et \`Instant\` dans le domaine
- [ ] 1.2 Dépôt \`SampleRepository\` : \`get\`, \`save\`, adaptateurs DBAL
- [ ] 1.10 Suite de contrat
- [ ] 1.3 REVIEW du socle : \`composer review\`

## 2. PWA

- [ ] 2.1 Adaptateur HTTP et port \`SampleApi\`
- [ ] 2.2 README : rôles et invitations

## 3. Conformité

- [ ] 3.1 Vérification de bout en bout contre la stack
`;

// Réglages d'un projet d'essai : deux hexagones, reconnus par leurs motifs.
const FACTORY = {
  hexagons: {
    api: { match: '\\bapi\\b|api/|\\bport\\b|adaptateur|dépôt|composer|dbal', group_match: '\\bapi\\b|socle|couche' },
    pwa: { match: '\\bpwa\\b|pwa/|composant|panneau|vitest|<[a-z]+(-[a-z]+)+>', group_match: '\\bpwa\\b|rendu' },
  },
};
const HEXAGONS = Object.entries(FACTORY.hexagons).map(([name, rule]) => ({ name, match: new RegExp(rule.match, 'i'), groupMatch: new RegExp(rule.group_match, 'i') }));

function project(name: string, content: string): string {
  const root = mkdtempSync(join(work, 'p-'));
  mkdirSync(join(root, '.awf'), { recursive: true });
  writeFileSync(join(root, '.awf', 'factory.json'), JSON.stringify(FACTORY));
  mkdirSync(join(root, 'openspec', 'changes', name), { recursive: true });
  writeFileSync(join(root, 'openspec', 'changes', name, 'tasks.md'), content);
  return root;
}

function cli(root: string, ...args: string[]) {
  const result = spawnSync('bash', [LAUNCHER, ...args], { encoding: 'utf8', env: { ...process.env, OPENSPEC_ROOT: root } });
  return { status: result.status, out: result.stdout, err: result.stderr };
}

test('list : les tâches ouvertes seulement, dans l\'ordre du fichier, avec leur groupe', () => {
  const tasks = openTasks(SAMPLE, HEXAGONS);

  assert.deepEqual(tasks.map((t) => t.id), ['1.2', '1.10', '1.3', '2.1', '2.2', '3.1']);
  assert.equal(tasks[0]?.group, '1. Socle de l\'API');
  assert.equal(tasks[3]?.group, '2. PWA');
  assert.equal(tasks[3]?.text, 'Adaptateur HTTP et port `SampleApi`');
});

const CASES: ReadonlyArray<readonly [string, string, string, string, string]> = [
  // texte, groupe, genre, hexagone, règle
  ['REVIEW de `pwa/` aux seuils', '5. PWA', 'review', 'pwa', 'review'],
  ['REVIEW de l\'API : `composer review`', '1. Socle', 'review', 'api', 'review'],
  ['REVIEW du socle', '1. Socle', 'review', 'api', 'review'],
  ['RED/GREEN/REVIEW : adaptateur `Run`', '3. X', 'slice', 'api', 'match'],
  ['README : rôles et invitations', '5. Conformité', 'manual', 'docs', 'docs'],
  ['Vérification de bout en bout contre la stack', '6. Essai', 'manual', 'e2e', 'e2e'],
  ['Dans un navigateur : deux sessions simultanées', '5. X', 'manual', 'e2e', 'e2e'],
  ['Adaptateur HTTP et port `SampleApi`', '4. Lectures', 'slice', 'api', 'match'],
  ['Adaptateurs DBAL de `api/src/Game`', '4. PWA', 'slice', 'api', 'match'],
  ['Composants : montants affichés', '5. Rendu', 'slice', 'pwa', 'match'],
  ['`<demo-home>` : liste des parties', '3. X', 'slice', 'pwa', 'match'],
  ['Service `docker` du compose', '2. Stack', 'manual', 'stack', 'stack'],
  ['Déplacer les ressources', '1. Couche UserInterface', 'slice', 'api', 'group-match'],
  ['Murs de quai, margelle', '2. Rendu', 'slice', 'pwa', 'group-match'],
  ['La PWA appelle l\'API', '3. X', 'manual', 'docs', 'both-tie'],
  ['RED/GREEN/REVIEW : battement de cœur', '3. Divers', 'slice', 'api', 'tdd-marker'],
  ['Sans indice', '3. Divers', 'manual', 'docs', 'default'],
];

for (const [text, group, kind, hexagon, rule] of CASES) {
  test(`classify : « ${text} » sous « ${group} » -> ${kind} ${hexagon} (${rule})`, () => {
    assert.deepEqual(classify(text, group, HEXAGONS), { kind, hexagon, rule });
  });
}

test('check : coche exactement la ligne de la tâche', () => {
  const after = checkTask(SAMPLE, '1.2');
  const before = SAMPLE.split('\n');
  const changed = after.split('\n').flatMap((line, index) => (line === before[index] ? [] : [[before[index], line]]));

  assert.deepEqual(changed, [['- [ ] 1.2 Dépôt `SampleRepository` : `get`, `save`, adaptateurs DBAL', '- [x] 1.2 Dépôt `SampleRepository` : `get`, `save`, adaptateurs DBAL']]);
});

test('check : 1.1 ne coche pas 1.10 et inversement', () => {
  assert.match(checkTask(SAMPLE, '1.10'), /- \[x\] 1\.10 Suite de contrat/);
  assert.throws(() => checkTask(SAMPLE, '1.1'), TaskNotOpen);
});

test('check : une tâche déjà cochée ou inconnue lève TaskNotOpen avec son contexte', () => {
  for (const id of ['1.1', '9.9']) {
    assert.throws(() => checkTask(SAMPLE, id, 'mon-change'), (error: unknown) => {
      assert.ok(error instanceof TaskNotOpen);
      assert.equal(error.id, id);
      assert.equal(error.change, 'mon-change');
      assert.doesNotMatch(error.message, new RegExp(id.replace('.', '\\.')));
      return true;
    });
  }
});

test('CLI list : un tableau JSON', () => {
  const root = project('demo', SAMPLE);
  const { status, out } = cli(root, 'list', 'demo');

  assert.equal(status, 0);
  const tasks = JSON.parse(out) as Array<{ id: string; kind: string; hexagon: string }>;
  assert.equal(tasks.length, 6);
  assert.deepEqual(tasks.find((t) => t.id === '1.3'), { id: '1.3', text: 'REVIEW du socle : `composer review`', group: '1. Socle de l\'API', kind: 'review', hexagon: 'api', rule: 'review', parallel: false });
});

test('CLI check : écrit tasks.md', () => {
  const root = project('demo', SAMPLE);
  const { status, out } = cli(root, 'check', 'demo', '2.1');

  assert.equal(status, 0);
  assert.match(out, /Tâche 2\.1 cochée/);
  assert.match(readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8'), /- \[x\] 2\.1 Adaptateur HTTP/);
});

test('CLI : change inconnu (code 1), tâche non ouverte (code 1), mauvais usage (code 2)', () => {
  const root = project('demo', SAMPLE);

  const unknown = cli(root, 'list', 'absent');
  assert.equal(unknown.status, 1);
  assert.match(unknown.err, /introuvable ou illisible/);
  assert.match(unknown.err, /Change : absent/);

  const closed = cli(root, 'check', 'demo', '1.1');
  assert.equal(closed.status, 1);
  assert.match(closed.err, /déjà cochée/);

  assert.equal(cli(root, 'check', 'demo').status, 2);
  assert.equal(cli(root).status, 2);
});

test('CLI ids, get, hexagons', () => {
  const root = project('demo', SAMPLE);

  assert.deepEqual(JSON.parse(cli(root, 'ids', 'demo').out), ['1.2', '1.10', '1.3', '2.1', '2.2', '3.1']);
  assert.equal(cli(root, 'get', 'demo', '2.1', 'hexagon').out, 'api');
  assert.equal(cli(root, 'get', 'demo', '2.2', 'text').out, 'README : rôles et invitations');
  assert.equal(cli(root, 'hexagons', 'demo').out, 'api\n');
  assert.equal(cli(root, 'get', 'demo', '2.1', 'couleur').status, 1);
  assert.match(cli(root, 'get', 'demo', '9.9', 'kind').err, /déjà cochée/);
});

test('hexagons : une tâche manuelle ne compte pas, une REVIEW compte', () => {
  const root = project('demo', '## 1. Docs\n\n- [ ] 1.1 README : parcours\n- [ ] 1.2 REVIEW de `pwa/` aux seuils\n');

  assert.equal(cli(root, 'hexagons', 'demo').out, 'pwa\n');
});

test('CLI close-reviews : coche les REVIEW et aucune autre tâche', () => {
  const root = project('demo', SAMPLE);
  const { out } = cli(root, 'close-reviews', 'demo');
  const content = readFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), 'utf8');

  assert.match(out, /1\.3/);
  assert.match(content, /- \[x\] 1\.3 REVIEW/);
  assert.match(content, /- \[ \] 1\.2 /);
});

test('report : tâches faites, tâche en échec et phase de la dernière porte', () => {
  const root = project('demo', SAMPLE);
  const dir = join(root, '.awf', 'status');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, 'apply-change.done'), '1.2\n1.10\n');
  writeFileSync(join(dir, 'apply-change.current'), '1.3\n');
  writeFileSync(join(dir, 'tdd-slice.json'), '{"phase":"review","hexagon":"api","code":30,"message":"revue en échec"}\n');

  assert.deepEqual(JSON.parse(cli(root, 'report', 'demo', 'failed').out), {
    change: 'demo',
    done: ['1.2', '1.10'],
    failed: { id: '1.3', phase: 'review', status: 30 },
    status: 'failed',
  });
  assert.deepEqual(JSON.parse(readFileSync(join(dir, 'apply-change.json'), 'utf8')).status, 'failed');
  assert.deepEqual(JSON.parse(cli(root, 'report', 'demo', 'done').out), { change: 'demo', done: ['1.2', '1.10'], failed: null, status: 'done' });
});

test('isParallelGroup : le marqueur termine le titre, sans égard à la casse ni aux accents', () => {
  for (const title of ['2. Rendu (parallèle)', '2. Rendu (Parallèle)', '2. Rendu (parallele)', '2. Rendu ( PARALLÈLE ) ']) assert.equal(isParallelGroup(title), true, title);
  for (const title of ['2. Rendu', '2. Rendu parallèle', '2. (parallèle) Rendu', '2. Rendu (parallèles)', '']) assert.equal(isParallelGroup(title), false, title);
});

test('list : parallel vaut vrai pour les tâches d\'un groupe marqué seulement', () => {
  const tasks = openTasks('## 1. Socle\n\n- [ ] 1.1 A\n\n## 2. Rendu (parallèle)\n\n- [ ] 2.1 B\n');

  assert.deepEqual(tasks.map((t) => [t.id, t.parallel]), [['1.1', false], ['2.1', true]]);
});

const GROUPS = `## 1. Socle de l'API

- [ ] 1.1 Dépôt \`A\` en DBAL
- [ ] 1.2 Dépôt \`B\` en DBAL

## 2. Rendu (parallèle)

- [ ] 2.1 Composant \`pwa/\` A
- [x] 2.2 Composant \`pwa/\` B
- [ ] 2.3 Composant \`pwa/\` C
- [ ] 2.4 REVIEW de \`pwa/\`
- [ ] 2.5 Composant \`pwa/\` D

## 3. Conformité

- [ ] 3.1 README : parcours
`;

test('batches : max_tasks 1, tout est séquentiel, groupe marqué compris', () => {
  assert.deepEqual(batches(openTasks(GROUPS), 1), ['seq:1.1', 'seq:1.2', 'seq:2.1', 'seq:2.3', 'seq:2.4', 'seq:2.5', 'seq:3.1']);
});

test('batches : max_tasks 2, les tâches ouvertes d\'un groupe marqué forment un lot parallèle, la REVIEW reste à sa place', () => {
  assert.deepEqual(batches(openTasks(GROUPS), 2), ['seq:1.1', 'seq:1.2', 'par:2.1 2.3 2.5', 'seq:2.4', 'seq:3.1']);
});

test('batches : un groupe sans marqueur reste séquentiel quel que soit max_tasks', () => {
  assert.deepEqual(batches(openTasks(GROUPS.replace(' (parallèle)', '')), 5), ['seq:1.1', 'seq:1.2', 'seq:2.1', 'seq:2.3', 'seq:2.4', 'seq:2.5', 'seq:3.1']);
});

test('batches : une seule tâche ouverte dans un groupe marqué n\'est pas un lot parallèle (reprise)', () => {
  const content = '## 1. Rendu (parallèle)\n\n- [x] 1.1 A\n- [ ] 1.2 Composant \`pwa/\` B\n- [x] 1.3 C\n';

  assert.deepEqual(batches(openTasks(content), 3), ['seq:1.2']);
});

test('batches : max_tasks invalide', () => {
  for (const value of [0, -1, 1.5, Number.NaN]) assert.throws(() => batches(openTasks(GROUPS), value), InvalidMaxTasks);
});

test('CLI batches : --max-tasks, sinon séquentiel, valeur invalide refusée', () => {
  const root = project('demo', GROUPS);

  assert.deepEqual(JSON.parse(cli(root, 'batches', 'demo').out), ['seq:1.1', 'seq:1.2', 'seq:2.1', 'seq:2.3', 'seq:2.4', 'seq:2.5', 'seq:3.1']);
  assert.deepEqual(JSON.parse(cli(root, 'batches', 'demo', '--max-tasks', '2').out), ['seq:1.1', 'seq:1.2', 'par:2.1 2.3 2.5', 'seq:2.4', 'seq:3.1']);
  for (const value of ['0', 'beaucoup']) {
    const run = cli(root, 'batches', 'demo', '--max-tasks', value);
    assert.equal(run.status, 1, value);
    assert.match(run.err, /entier supérieur ou égal à 1/, value);
  }
  assert.equal(cli(root, 'batches', 'demo', '--max-tasks').status, 1);
});

test('CLI get parallel : vrai ou faux en texte', () => {
  const root = project('demo', GROUPS);

  assert.equal(cli(root, 'get', 'demo', '2.1', 'parallel').out, 'true');
  assert.equal(cli(root, 'get', 'demo', '1.1', 'parallel').out, 'false');
});

test('task-report : done, skipped, et failed avec la phase de la dernière porte', () => {
  const root = project('demo', SAMPLE);
  const dir = join(root, '.awf', 'status');
  mkdirSync(dir, { recursive: true });

  assert.deepEqual(JSON.parse(cli(root, 'task-report', 'demo', '1.2', 'done').out), { change: 'demo', task: '1.2', status: 'done', failed: null });
  assert.deepEqual(JSON.parse(readFileSync(join(dir, 'apply-task.json'), 'utf8')).status, 'done');
  assert.equal(JSON.parse(cli(root, 'task-report', 'demo', '1.3', 'skipped').out).status, 'skipped');

  writeFileSync(join(dir, 'tdd-slice.json'), '{"phase":"green","hexagon":"api","code":20,"message":"test en échec"}\n');
  assert.deepEqual(JSON.parse(cli(root, 'task-report', 'demo', '1.2', 'failed').out), { change: 'demo', task: '1.2', status: 'failed', failed: { phase: 'green', status: 20 } });
  assert.equal(cli(root, 'task-report', 'demo', '1.2', 'peut-etre').status, 2);
});

test('record-run-tasks : les tâches fusionnées entrent dans les tâches faites, la première en échec devient la tâche en cours', () => {
  const root = project('demo', SAMPLE);
  const dir = join(root, '.awf', 'status');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, 'apply-change.done'), '1.1\n');
  writeFileSync(join(dir, 'run-tasks.json'), JSON.stringify({ tasks: { '2.1': { status: 'done', merged: true }, '2.2': { status: 'failed', merged: false }, '2.3': { status: 'done', merged: false, conflict_files: ['README.md'] } }, status: 'failed' }));

  assert.match(cli(root, 'record-run-tasks', 'demo').out, /fusionnées : 2\.1\./);
  assert.equal(readFileSync(join(dir, 'apply-change.done'), 'utf8'), '1.1\n2.1\n');
  assert.equal(readFileSync(join(dir, 'apply-change.current'), 'utf8'), '2.2\n');
  assert.deepEqual(JSON.parse(cli(root, 'report', 'demo', 'failed').out).failed, { id: '2.2', phase: 'parallel', status: null });
});

test('record-run-tasks : tout est fusionné, rien n\'est en échec', () => {
  const root = project('demo', SAMPLE);
  const dir = join(root, '.awf', 'status');
  mkdirSync(dir, { recursive: true });
  writeFileSync(join(dir, 'run-tasks.json'), JSON.stringify({ tasks: { '2.1': { status: 'done', merged: true }, '2.3': { status: 'done', merged: true } }, status: 'done' }));

  cli(root, 'record-run-tasks', 'demo');

  assert.equal(readFileSync(join(dir, 'apply-change.done'), 'utf8'), '2.1\n2.3\n');
  assert.equal(existsSync(join(dir, 'apply-change.current')), false);
  assert.equal(cli(root, 'record-run-tasks', 'inconnu').status, 0);
});

test('classify : sans hexagone configuré, seules les règles génériques s\'appliquent', () => {
  assert.deepEqual(classify('Adaptateur HTTP', '1. X'), { kind: 'manual', hexagon: 'docs', rule: 'default' });
  assert.deepEqual(classify('README : parcours', '1. X'), { kind: 'manual', hexagon: 'docs', rule: 'docs' });
  assert.deepEqual(classify('REVIEW finale', '1. X'), { kind: 'review', hexagon: 'docs', rule: 'review' });
});

test('loadHexagons : un factory.json absent ou invalide lève FactoryConfigInvalid avec sa cause', () => {
  const previous = process.env.OPENSPEC_ROOT;
  try {
    process.env.OPENSPEC_ROOT = mkdtempSync(join(work, 'none-'));
    assert.throws(() => loadHexagons(), (error: unknown) => error instanceof FactoryConfigInvalid && error.cause !== undefined);
  } finally {
    if (previous === undefined) delete process.env.OPENSPEC_ROOT; else process.env.OPENSPEC_ROOT = previous;
  }
});

test('CLI list : sans factory.json, le message dit quel fichier compléter (code 1)', () => {
  const root = mkdtempSync(join(work, 'bare-'));
  mkdirSync(join(root, 'openspec', 'changes', 'demo'), { recursive: true });
  writeFileSync(join(root, 'openspec', 'changes', 'demo', 'tasks.md'), SAMPLE);
  const { status, err } = cli(root, 'list', 'demo');

  assert.equal(status, 1);
  assert.match(err, /\.awf\/factory\.json/);
});
