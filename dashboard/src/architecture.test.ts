// @vitest-environment node
import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join, relative, resolve, sep } from 'node:path';

type Layer = 'domain' | 'application' | 'infrastructure' | 'ui';

/** Couches internes autorisées, et paquets externes autorisés, par couche. */
const RULES: Record<Layer, { layers: Layer[]; packages: string[] }> = {
  domain: { layers: ['domain'], packages: [] },
  application: { layers: ['domain', 'application'], packages: ['rxjs'] },
  infrastructure: { layers: ['domain', 'application', 'infrastructure'], packages: ['rxjs', 'js-yaml', '@viz-js/viz'] },
  ui: { layers: ['domain', 'application', 'infrastructure', 'ui'], packages: ['rxjs', 'd3'] },
};

const src = join(__dirname);
const files = (dir: string): string[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((e) => (e.isDirectory() ? files(join(dir, e.name)) : [join(dir, e.name)]));

/** Couche de `src` où tombe l'import relatif `spec` écrit dans `file`. */
const layerOf = (file: string, spec: string): Layer | undefined =>
  relative(src, resolve(dirname(file), spec)).split(sep)[0] as Layer | undefined;

describe('layerOf', () => {
  const at = (...segments: string[]): string => join(src, ...segments);

  it('resolves a same-folder import to the layer of the importing file', () => {
    expect(layerOf(at('ui', 'shell.ts'), './labels')).toBe('ui');
  });

  it('resolves a parent import from a layer folder to the named layer', () => {
    expect(layerOf(at('ui', 'shell.ts'), '../application/runs')).toBe('application');
  });

  it('resolves a parent import from a layer subfolder to the layer above it', () => {
    expect(layerOf(at('ui', 'positronic', 'nav.ts'), '../labels')).toBe('ui');
  });

  it('resolves a same-folder import from a layer subfolder to its layer', () => {
    expect(layerOf(at('ui', 'positronic', 'nav.ts'), './icons')).toBe('ui');
  });

  it('resolves a two-level parent import from a layer subfolder to another layer', () => {
    expect(layerOf(at('ui', 'positronic', 'nav.ts'), '../../domain/run')).toBe('domain');
  });
});

describe('dependency direction', () => {
  for (const layer of Object.keys(RULES) as Layer[]) {
    for (const file of files(join(src, layer)).filter((f) => f.endsWith('.ts') && !f.endsWith('.test.ts'))) {
      it(`${layer}/${file.split('/').pop()} imports only what its layer allows`, () => {
        const imports = [...readFileSync(file, 'utf8').matchAll(/from '([^']+)'/g)].map((m) => m[1]!);
        for (const spec of imports) {
          if (spec.startsWith('.')) {
            expect(RULES[layer].layers, `${spec} from ${layer}`).toContain(layerOf(file, spec));
          } else {
            expect(RULES[layer].packages, `${spec} from ${layer}`).toContain(spec);
          }
        }
      });
    }
  }
});
