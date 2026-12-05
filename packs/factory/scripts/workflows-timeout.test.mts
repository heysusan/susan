import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const DOSSIER = join(dirname(fileURLToPath(import.meta.url)), '..', 'workflows');
const MINIMUM = 28_800; // 8 heures : une revue complète tient largement dans un sous-workflow

/** Les étapes `call_workflow` d'un workflow : nom et bloc de texte (les étapes sont à deux espaces d'indentation). */
function appelsDeSousWorkflow(texte: string): { etape: string; bloc: string }[] {
  const blocs = texte.split(/^(?=  [A-Za-z_][\w-]*:\s*$)/m);
  return blocs
    .filter((bloc) => /^ {4}type:\s*call_workflow\s*$/m.test(bloc))
    .map((bloc) => ({ etape: bloc.match(/^ {2}([\w-]+):/)?.[1] ?? '?', bloc }));
}

test('chaque appel de sous-workflow porte un délai explicite d\'au moins 8 heures', () => {
  const fautes: string[] = [];
  let appels = 0;
  for (const fichier of readdirSync(DOSSIER).filter((nom) => nom.endsWith('.yaml'))) {
    for (const { etape, bloc } of appelsDeSousWorkflow(readFileSync(join(DOSSIER, fichier), 'utf8'))) {
      appels += 1;
      const delai = Number(bloc.match(/^ {4}timeout:\s*(\d+)\s*$/m)?.[1] ?? 0);
      if (delai < MINIMUM) fautes.push(`${fichier}, étape ${etape}`);
    }
  }

  assert.ok(appels >= 3, 'le test doit voir les appels de apply-change et apply-task');
  assert.deepEqual(fautes, [], 'Ajoutez « timeout: 28800 » à ces étapes : AWF coupe un sous-workflow sans délai explicite après 5 minutes.');
});

test('le lecteur de blocs repère un appel sans délai', () => {
  const exemple = 'states:\n  initial: a\n  a:\n    type: call_workflow\n    workflow: b\n    on_success: done\n  done:\n    type: terminal\n';
  const appels = appelsDeSousWorkflow(exemple);

  assert.equal(appels.length, 1);
  assert.equal(appels[0]?.etape, 'a');
  assert.doesNotMatch(appels[0]?.bloc ?? '', /timeout/);
});
