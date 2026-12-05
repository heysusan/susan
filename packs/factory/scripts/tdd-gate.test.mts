import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const SCRIPT = join(dirname(fileURLToPath(import.meta.url)), 'tdd-gate.sh');
const work = mkdtempSync(join(tmpdir(), 'tdd-gate-'));
after(() => rmSync(work, { recursive: true, force: true }));

// Réglages du projet jetable : deux hexagones sans rapport avec un langage ou un projet réel.
const FACTORY = {
  hexagons: {
    core: { root: 'core', test: 'make -C core test', review: 'make -C core review', red: 'run-core --report $TDD_REPORT_REL $TDD_FILES_REL', test_pattern: '^core/tests/.*_spec\\.txt$', report: 'core/reports/gate-red.xml' },
    ui: { root: 'ui', test: 'npm --prefix ui run test', review: 'npm --prefix ui run review', red: 'cd ui && run-ui --out $TDD_REPORT_REL $TDD_FILES_REL', test_pattern: '^ui/tests/.*\\.test\\.ts$', report: 'ui/reports/gate-red.xml' },
  },
};
mkdirSync(join(work, '.awf'), { recursive: true });
writeFileSync(join(work, '.awf', 'factory.json'), JSON.stringify(FACTORY));

const report = (tests: number, failures: number, errors = 0) =>
  `printf '<testsuites tests="${tests}" failures="${failures}" errors="${errors}"></testsuites>' > "$TDD_REPORT"`;

function gate(phase: string, hexagon: string, env: Record<string, string> = {}, args: string[] = []) {
  const statusFile = join(work, `status-${Math.random().toString(36).slice(2)}.json`);
  const result = spawnSync('bash', [SCRIPT, phase, hexagon, ...args], {
    encoding: 'utf8',
    cwd: work,
    env: { ...process.env, TDD_STATUS_FILE: statusFile, TDD_REPORT: join(work, 'gate.xml'), ...env },
  });
  return { status: result.status, output: `${result.stdout}${result.stderr}`, statusFile };
}

test('RED : un test en échec dans le rapport ouvre la phase GREEN', () => {
  const { status, output } = gate('red', 'core', { TDD_RED_CMD: report(3, 1) });

  assert.equal(status, 0);
  assert.match(output, /1 échec\(s\) de test sur 3/);
});

test('RED : une erreur de test compte comme un échec', () => {
  assert.equal(gate('red', 'ui', { TDD_RED_CMD: report(2, 0, 1) }).status, 0);
});

test('RED : un test qui réussit sans code de production ne prouve rien (code 10)', () => {
  const { status, output } = gate('red', 'core', { TDD_RED_CMD: report(3, 0) });

  assert.equal(status, 10);
  assert.match(output, /ne prouve rien/);
});

test('RED : un échec de démarrage sans rapport de test est refusé (code 12)', () => {
  const { status, output } = gate('red', 'ui', { TDD_RED_CMD: 'echo "Error: No projects matched the filter"; exit 1' });

  assert.equal(status, 12);
  assert.match(output, /aucun rapport de test/);
  assert.match(output, /No projects matched/);
});

test('RED : le dossier du rapport est créé s\'il manque', () => {
  const { status } = gate('red', 'core', { TDD_RED_CMD: report(2, 1), TDD_REPORT: join(work, 'neuf', 'sous', 'gate.xml') });

  assert.equal(status, 0);
});

test('RED : un rapport périmé d\'une exécution précédente n\'est pas relu', () => {
  gate('red', 'core', { TDD_RED_CMD: report(3, 1), TDD_REPORT: join(work, 'stale.xml') });

  assert.equal(gate('red', 'core', { TDD_RED_CMD: 'exit 1', TDD_REPORT: join(work, 'stale.xml') }).status, 12);
});

test('RED : sans fichier de test nouveau ou modifié, la phase est refusée (code 11)', () => {
  const { status, output } = gate('red', 'core');

  assert.equal(status, 11);
  assert.match(output, /au moins un test/);
});

test('RED : les fichiers de la tranche sont passés à la commande', () => {
  const ui = gate('red', 'ui', { TDD_DRY_RUN: '1', TDD_REPORT: 'ui/reports/gate-red.xml' }, ['ui/tests/trial/a.unit.test.ts']);
  assert.match(ui.output, /cd ui && run-ui --out reports\/gate-red\.xml tests\/trial\/a\.unit\.test\.ts/);

  const core = gate('red', 'core', { TDD_DRY_RUN: '1', TDD_REPORT: 'core/reports/gate-red.xml' }, ['core/tests/Shared/foo_spec.txt']);
  assert.match(core.output, /run-core --report reports\/gate-red\.xml tests\/Shared\/foo_spec\.txt/);
});

test('GREEN : des tests qui réussissent ouvrent la phase REVIEW', () => {
  assert.equal(gate('green', 'ui', { TDD_TEST_CMD: 'echo "37 passed"' }).status, 0);
});

test('GREEN : un test qui échoue arrête le workflow avant REVIEW (code 20)', () => {
  const { status, output } = gate('green', 'ui', { TDD_TEST_CMD: 'echo "AssertionError"; exit 1' });

  assert.equal(status, 20);
  assert.match(output, /AssertionError/);
  assert.match(output, /REVIEW n'est pas lancée/);
});

test('REVIEW : une revue sans erreur passe', () => {
  assert.equal(gate('review', 'core', { TDD_REVIEW_CMD: 'echo "MSI 100%"' }).status, 0);
});

test('REVIEW : une revue en échec renvoie la sortie brute de l\'outil (code 30)', () => {
  const { status, output } = gate('review', 'core', {
    TDD_REVIEW_CMD: 'echo "src/Probe/Age.php:11 [M] GreaterThanOrEqualTo"; exit 1',
  });

  assert.equal(status, 30);
  assert.match(output, /src\/Probe\/Age\.php:11 \[M\] GreaterThanOrEqualTo/);
});

test('REVIEW : la sortie brute de l\'outil est conservée dans un fichier pour l\'agent de correction', () => {
  const output = join(work, 'review-last.txt');
  gate('review', 'core', { TDD_REVIEW_CMD: 'echo "src/A.php:3 erreur"; exit 1', TDD_REVIEW_OUTPUT: output });

  assert.match(readFileSync(output, 'utf8'), /src\/A\.php:3 erreur/);
});

test('le statut de chaque phase est écrit dans un fichier lisible par un orchestrateur', () => {
  const failed = gate('green', 'ui', { TDD_TEST_CMD: 'exit 1' });
  assert.deepEqual(JSON.parse(readFileSync(failed.statusFile, 'utf8')), { phase: 'green', hexagon: 'ui', code: 20, message: 'test en échec' });

  const ok = gate('review', 'core', { TDD_REVIEW_CMD: 'true' });
  assert.equal(JSON.parse(readFileSync(ok.statusFile, 'utf8')).code, 0);
});

test('les commandes de chaque hexagone viennent de factory.json', () => {
  const dry = { TDD_DRY_RUN: '1' };

  assert.match(gate('green', 'core', dry).output, /make -C core test/);
  assert.match(gate('review', 'core', dry).output, /make -C core review/);
  assert.match(gate('green', 'ui', dry).output, /npm --prefix ui run test/);
  assert.match(gate('review', 'ui', dry).output, /npm --prefix ui run review/);
});

test('FINAL : une revue déjà réussie n\'est pas relancée', () => {
  const ok = gate('review', 'core', { TDD_REVIEW_CMD: 'true' });
  const final = gate('final', 'core', { TDD_STATUS_FILE: ok.statusFile, TDD_REVIEW_CMD: 'echo MARQUEUR_REVUE; exit 1' });

  assert.equal(final.status, 0);
  assert.match(final.output, /déjà réussi/);
  assert.doesNotMatch(final.output, /MARQUEUR_REVUE/);
});

test('FINAL : après une revue en échec, la revue est relancée et juge', () => {
  const failed = gate('review', 'core', { TDD_REVIEW_CMD: 'exit 1' });
  const final = gate('final', 'core', { TDD_STATUS_FILE: failed.statusFile, TDD_REVIEW_CMD: 'echo MARQUEUR_REVUE; exit 1' });

  assert.equal(final.status, 30);
  assert.match(final.output, /MARQUEUR_REVUE/);
});

test('le mode simulé n\'écrit aucun statut', () => {
  const { statusFile } = gate('green', 'ui', { TDD_DRY_RUN: '1' });

  assert.equal(existsSync(statusFile), false);
});

test('une phase inconnue est un mauvais usage (code 2)', () => {
  assert.equal(gate('blue', 'core').status, 2);
});

test('un hexagone absent de factory.json arrête la phase (code 2) et nomme le fichier à compléter', () => {
  const { status, output } = gate('green', 'mobile');

  assert.equal(status, 2);
  assert.match(output, /mobile/);
  assert.match(output, /\.awf\/factory\.json/);
});

test('un fichier factory.json absent arrête la phase (code 2) avec la même consigne', () => {
  const { status, output } = gate('green', 'core', { FACTORY_CONFIG: join(work, 'inexistant.json') });

  assert.equal(status, 2);
  assert.match(output, /factory\.json/);
});

test('une clé manquante pour la phase est nommée (code 2)', () => {
  const partial = join(work, 'partial.json');
  writeFileSync(partial, JSON.stringify({ hexagons: { core: { root: 'core' } } }));
  const { status, output } = gate('green', 'core', { FACTORY_CONFIG: partial });

  assert.equal(status, 2);
  assert.match(output, /« test »/);
});
