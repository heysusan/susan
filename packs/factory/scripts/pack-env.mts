// Installe le pack dans une configuration AWF jetable : les tests lancent les vrais workflows du pack sans toucher
// à la configuration de l'utilisateur. Rend les variables d'environnement à passer à awf.
import { cpSync, mkdirSync, mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const PACK = join(dirname(fileURLToPath(import.meta.url)), '..');

export function packEnv(): { env: Record<string, string>; root: string } {
  const root = mkdtempSync(join(tmpdir(), 'factory-pack-'));
  for (const dir of ['workflows', 'scripts', 'prompts']) {
    mkdirSync(join(root, 'config', 'awf'), { recursive: true });
    cpSync(join(PACK, dir), join(root, 'config', 'awf', dir), { recursive: true });
  }
  return { env: { XDG_CONFIG_HOME: join(root, 'config'), XDG_DATA_HOME: join(root, 'data') }, root };
}
