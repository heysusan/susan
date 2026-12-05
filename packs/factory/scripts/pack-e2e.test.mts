// Essai de bout en bout du pack : le vrai worktree.sh, les vrais apply-many, apply-change et apply-task, sur un dépôt git
// jetable. Seuls tdd-slice et free-task (qui lancent des agents) sont remplacés par des doubles locaux au projet.
// Trois changes : alpha réussit, beta échoue à sa tâche, gamma entre en conflit avec alpha à la fusion.
// Ignoré quand awf, git, jq ou openspec manque.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, test } from 'node:test';
import { packEnv } from './pack-env.mts';

const available = ['awf', 'git', 'jq', 'node'].every((tool) => spawnSync(tool, ['--version'], { encoding: 'utf8' }).error === undefined);
const work = mkdtempSync(join(tmpdir(), 'pack-e2e-'));
const pack = packEnv();
after(() => { rmSync(work, { recursive: true, force: true }); rmSync(pack.root, { recursive: true, force: true }); });

const STUB = (name: string) => `name: ${name}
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
      case '{{.inputs.change}}' in
        beta) echo "échec voulu"; exit 1 ;;
        alpha|gamma) echo '{{.inputs.change}}' > a.txt ;;
      esac
      echo fait > "fait-{{.inputs.change}}.txt"
    on_success: done
    on_failure: {message: "double en échec", status: 20}
  done:
    type: terminal
    status: success
`;

function sh(cwd: string, ...args: string[]) {
  return spawnSync(args[0] ?? '', args.slice(1), { cwd, encoding: 'utf8' });
}

function project(): string {
  const root = mkdtempSync(join(work, 'p-'));
  sh(root, 'git', 'init', '-q', '-b', 'main');
  sh(root, 'git', 'config', 'user.email', 'essai@example.test');
  sh(root, 'git', 'config', 'user.name', 'Essai');
  mkdirSync(join(root, '.awf', 'workflows'), { recursive: true });
  writeFileSync(join(root, '.awf', 'workflows', 'tdd-slice.yaml'), STUB('tdd-slice'));
  writeFileSync(join(root, '.awf', 'workflows', 'free-task.yaml'), STUB('free-task'));
  writeFileSync(join(root, '.awf', 'factory.json'), JSON.stringify({ hexagons: { core: { root: '.', match: 'noyau', test: 'true', review: 'true' } } }));
  writeFileSync(join(root, '.gitignore'), '.worktrees/\n.awf/status/\n');
  for (const change of ['alpha', 'beta', 'gamma']) {
    mkdirSync(join(root, 'openspec', 'changes', change), { recursive: true });
    writeFileSync(join(root, 'openspec', 'changes', change, 'tasks.md'), `## 1. Noyau\n\n- [ ] 1.1 Écrire le noyau de ${change}\n`);
  }
  sh(root, 'git', 'add', '-A');
  sh(root, 'git', 'commit', '-q', '-m', 'départ');
  return root;
}

test('apply-many : alpha fusionné, beta en échec et conservé, gamma en conflit et conservé, claims rendus', { skip: !available }, () => {
  const root = project();
  const result = spawnSync('awf', ['run', 'apply-many', '--output', 'buffered', '--input', 'changes=alpha beta gamma'], { cwd: root, encoding: 'utf8', env: { ...process.env, ...pack.env, FACTORY_REQUIRED: 'git jq node' } });
  const report = JSON.parse(readFileSync(join(root, '.awf', 'status', 'apply-many.json'), 'utf8')) as { status: string; e2e: string; changes: Array<{ change: string; applied: boolean; merged: boolean; conflict: string[] }> };
  const by = (name: string) => report.changes.find((c) => c.change === name);

  assert.notEqual(result.status, 0);
  assert.equal(report.status, 'failed');
  assert.equal(report.e2e, 'skipped');
  assert.equal(by('alpha')?.merged, true);
  assert.equal(by('beta')?.applied, false);
  assert.equal(by('beta')?.merged, false);
  assert.equal(by('gamma')?.merged, false);
  assert.deepEqual(by('gamma')?.conflict, ['a.txt']);

  assert.equal(readFileSync(join(root, 'a.txt'), 'utf8').trim(), 'alpha');
  assert.equal(existsSync(join(root, '.worktrees', 'alpha')), false);
  assert.equal(existsSync(join(root, '.worktrees', 'beta')), true);
  assert.equal(existsSync(join(root, '.worktrees', 'gamma')), true);
  assert.equal(sh(root, 'git', 'status', '--porcelain', '--untracked-files=no').stdout.trim(), '');
  assert.deepEqual(sh(root, 'ls', join('.git', 'factory', 'claims')).stdout.trim(), '');
  assert.match(readFileSync(join(root, 'openspec', 'changes', 'alpha', 'tasks.md'), 'utf8'), /- \[x\] 1\.1/);
});
