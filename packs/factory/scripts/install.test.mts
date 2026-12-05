// install.sh éprouvé dans des dossiers jetables : aucune écriture dans la configuration réelle de l'utilisateur.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';

const INSTALL = join(dirname(fileURLToPath(import.meta.url)), '..', 'install.sh');
const work = mkdtempSync(join(tmpdir(), 'install-'));
after(() => rmSync(work, { recursive: true, force: true }));

function install(args: string[], env: Record<string, string> = {}, dirs = mkdtempSync(join(work, 'd-'))) {
  const result = spawnSync('bash', [INSTALL, ...args], {
    encoding: 'utf8',
    input: '',
    env: { ...process.env, XDG_CONFIG_HOME: join(dirs, 'config'), FACTORY_SKILLS_DIR: join(dirs, 'skills'), ...env },
  });
  return { status: result.status, out: `${result.stdout}${result.stderr}`, dirs };
}

test('install --yes : copie workflows, scripts, prompts et skill, sans les tests, et garde le bit exécutable', () => {
  const { status, dirs } = install(['--yes']);

  assert.equal(status, 0);
  assert.ok(existsSync(join(dirs, 'config', 'awf', 'workflows', 'apply-many.yaml')));
  assert.ok(existsSync(join(dirs, 'config', 'awf', 'prompts', 'tdd-red.md')));
  assert.ok(existsSync(join(dirs, 'skills', 'factory-orchestrator', 'SKILL.md')));
  assert.equal(existsSync(join(dirs, 'config', 'awf', 'scripts', 'worktree.test.mts')), false);
  assert.ok((statSync(join(dirs, 'config', 'awf', 'scripts', 'worktree.sh')).mode & 0o100) !== 0);
  assert.match(readFileSync(join(dirs, 'config', 'awf', 'factory-installed.txt'), 'utf8'), /workflows\/apply-many\.yaml/);
});

test('install : une seconde exécution sans écart n\'a rien à mettre à jour', () => {
  const first = install(['--yes']);
  const again = install(['--yes'], {}, first.dirs);

  assert.equal(again.status, 0);
  assert.match(again.out, /Rien à mettre à jour/);
});

test('install : un fichier modifié est montré en différence, et refusé sans --yes hors terminal', () => {
  const first = install(['--yes']);
  const target = join(first.dirs, 'config', 'awf', 'workflows', 'apply-many.yaml');
  writeFileSync(target, 'modifié à la main\n');
  const again = install([], {}, first.dirs);

  assert.equal(again.status, 1);
  assert.match(again.out, /modifié à la main/);
  assert.match(again.out, /--yes/);
  assert.equal(readFileSync(target, 'utf8'), 'modifié à la main\n');
});

test('install : un awf plus ancien que le minimum du pack arrête tout avant d\'écrire', () => {
  const dirs = mkdtempSync(join(work, 'old-'));
  mkdirSync(join(dirs, 'bin'));
  writeFileSync(join(dirs, 'bin', 'awf'), '#!/usr/bin/env bash\necho "awf version 0.1.0"\n', { mode: 0o755 });
  const { status, out } = install(['--yes'], { AWF_BIN: join(dirs, 'bin', 'awf') }, dirs);

  assert.equal(status, 1);
  assert.match(out, /0\.11\.0/);
  assert.equal(existsSync(join(dirs, 'config')), false);
});
