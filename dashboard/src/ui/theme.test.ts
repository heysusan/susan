import { existsSync, readdirSync, readFileSync } from 'node:fs';

// Reads dashboard/positronic.css as text: jsdom does not evaluate light-dark(), so the
// token pairs are extracted and checked here, as the test strategy of design.md says.
const CSS_URL = new URL('../../positronic.css', import.meta.url);

type Theme = 'light' | 'dark';
type Edition = 'solo' | 'nexus';
type Pair = { light: string; dark: string };

function stylesheet(): string {
  // ponytail: an absent file reads as empty, so each test fails on its assertion, not at load.
  return existsSync(CSS_URL) ? readFileSync(CSS_URL, 'utf8').replace(/\/\*[\s\S]*?\*\//g, '') : '';
}

// Declarations of the innermost rule whose selector is exactly `selector`.
function declarations(css: string, selector: string): Map<string, string> {
  const result = new Map<string, string>();
  for (const rule of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    if (rule[1]!.trim() !== selector) continue;
    for (const decl of rule[2]!.matchAll(/(--pos-[\w-]+)\s*:\s*([^;]+);?/g)) {
      result.set(decl[1]!, decl[2]!.trim());
    }
  }
  return result;
}

const ARG = String.raw`((?:[^(),]|\([^()]*\))+)`;
const LIGHT_DARK = new RegExp(String.raw`^light-dark\(\s*${ARG},\s*${ARG}\)$`);

function pair(value: string | undefined): Pair | undefined {
  const match = value?.match(LIGHT_DARK);
  return match ? { light: match[1]!.trim(), dark: match[2]!.trim() } : undefined;
}

function tokens(edition: Edition): Map<string, string> {
  const css = stylesheet();
  const base = declarations(css, ':root');
  if (edition === 'solo') return base;
  return new Map([...base, ...declarations(css, ':root[data-edition="nexus"]')]);
}

function color(edition: Edition, theme: Theme, token: string): string | undefined {
  return pair(tokens(edition).get(token))?.[theme];
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi! + 0.05) / (lo! + 0.05);
}

// The normative list of "Contrastes mesurés (WCAG 2.1)" in design.md, and the field border couple of design D7
// of the change positronic-token-extensions.
const TEXT = 4.5;
const FOCUS = 3;
const NON_TEXT = 3;
const COUPLES: Array<[string, string, number]> = [
  ['--pos-ink', '--pos-paper', TEXT],
  ['--pos-ink', '--pos-page', TEXT],
  ['--pos-ink', '--pos-surface', TEXT],
  ['--pos-ink', '--pos-accent-tint', TEXT],
  ['--pos-muted', '--pos-paper', TEXT],
  ['--pos-muted', '--pos-page', TEXT],
  ['--pos-muted', '--pos-surface', TEXT],
  ['--pos-muted', '--pos-accent-tint', TEXT],
  ['--pos-accent', '--pos-paper', TEXT],
  ['--pos-accent', '--pos-page', FOCUS],
  ['--pos-accent', '--pos-surface', FOCUS],
  ['--pos-accent', '--pos-err-tint', FOCUS],
  ['--pos-accent', '--pos-accent-tint', TEXT],
  ['--pos-accent-strong', '--pos-paper', TEXT],
  ['--pos-accent-strong', '--pos-accent-tint', TEXT],
  ['--pos-on-accent', '--pos-accent', TEXT],
  ['--pos-ok', '--pos-paper', TEXT],
  ['--pos-ok', '--pos-ok-tint', TEXT],
  ['--pos-ok', '--pos-surface', TEXT],
  ['--pos-ok', '--pos-accent-tint', TEXT],
  ['--pos-err', '--pos-paper', TEXT],
  ['--pos-err', '--pos-err-tint', TEXT],
  ['--pos-err', '--pos-surface', TEXT],
  ['--pos-err', '--pos-accent-tint', TEXT],
  ['--pos-ink', '--pos-err-tint', TEXT],
  ['--pos-muted', '--pos-err-tint', TEXT],
  ['--pos-warn', '--pos-paper', TEXT],
  ['--pos-warn', '--pos-page', TEXT],
  ['--pos-warn', '--pos-surface', TEXT],
  ['--pos-warn', '--pos-accent-tint', TEXT],
  ['--pos-field-border', '--pos-paper', NON_TEXT],
];

const CASES = (['solo', 'nexus'] as const).flatMap((edition) =>
  (['light', 'dark'] as const).flatMap((theme) =>
    COUPLES.map(([fg, bg, min]) => ({ edition, theme, fg, bg, min })),
  ),
);

describe('Positronic tokens in positronic.css', () => {
  it('gives controls a 16 px radius, cards 20 px and icon boxes 12 px', () => {
    const base = tokens('solo');
    expect(base.get('--pos-radius-control')).toBe('16px');
    expect(base.get('--pos-radius-card')).toBe('20px');
    expect(base.get('--pos-radius-icon')).toBe('12px');
  });

  it.each(CASES)(
    'keeps $fg on $bg above $min:1 in the $theme theme of $edition',
    ({ edition, theme, fg, bg, min }) => {
      const ink = color(edition, theme, fg);
      const ground = color(edition, theme, bg);
      expect(ink, `${fg} in light-dark()`).toEqual(expect.stringMatching(/^#[0-9a-f]{6}$/i));
      expect(ground, `${bg} in light-dark()`).toEqual(expect.stringMatching(/^#[0-9a-f]{6}$/i));
      expect(contrast(ink!, ground!)).toBeGreaterThanOrEqual(min);
    },
  );

  it('reads the field border as its light-dark pair', () => {
    expect(tokens('solo').get('--pos-field-border')).toBe('light-dark(#868F9F, #66738E)');
  });

  it('measures the field border on the paper at the ratios of the mockup', () => {
    const ratio = (theme: Theme) =>
      contrast(color('solo', theme, '--pos-field-border') ?? '', color('solo', theme, '--pos-paper') ?? '').toFixed(2);
    expect(ratio('light')).toBe('3.26');
    expect(ratio('dark')).toBe('3.58');
  });

  it('declares the motion and layer tokens', () => {
    const base = tokens('solo');
    const names = [
      '--pos-dur-press', '--pos-dur-drawer-in', '--pos-dur-drawer-out', '--pos-dur-flash',
      '--pos-z-topbar', '--pos-z-tooltip', '--pos-z-nav-scrim', '--pos-z-nav-drawer', '--pos-z-skip-link',
    ];
    expect(Object.fromEntries(names.map((name) => [name, base.get(name)]))).toEqual({
      '--pos-dur-press': '160ms',
      '--pos-dur-drawer-in': '250ms',
      '--pos-dur-drawer-out': '200ms',
      '--pos-dur-flash': '600ms',
      '--pos-z-topbar': '1',
      '--pos-z-tooltip': '2',
      '--pos-z-nav-scrim': '5',
      '--pos-z-nav-drawer': '6',
      '--pos-z-skip-link': '10',
    });
  });

  // The values of these tokens at db71a112, before the change positronic-token-extensions.
  const KEPT: Record<string, string> = {
    '--pos-s1': '4px',
    '--pos-s2': '8px',
    '--pos-s3': '12px',
    '--pos-s4': '16px',
    '--pos-s6': '24px',
    '--pos-s8': '32px',
    '--pos-fs-sm': '12px',
    '--pos-fs-body': '14px',
    '--pos-fs-lg': '16px',
    '--pos-fs-xl': '20px',
    '--pos-radius-control': '16px',
    '--pos-radius-card': '20px',
    '--pos-radius-icon': '12px',
    '--pos-card-padding': '22px',
  };
  const ACCENTS: Record<Edition, Record<string, string>> = {
    solo: {
      '--pos-accent': 'light-dark(#2563EB, #7EA6FF)',
      '--pos-accent-strong': 'light-dark(#1D4ED8, #A3BFFF)',
      '--pos-accent-tint': 'light-dark(#EEF3FE, #1C2840)',
    },
    nexus: {
      '--pos-accent': 'light-dark(#6D28D9, #B69CFF)',
      '--pos-accent-strong': 'light-dark(#5B21B6, #CDBBFF)',
      '--pos-accent-tint': 'light-dark(#F3EFFD, #261E3D)',
    },
  };

  it('keeps the declared values of the existing tokens', () => {
    const pick = (edition: Edition, expected: Record<string, string>) => {
      const declared = tokens(edition);
      return Object.fromEntries(Object.keys(expected).map((name) => [name, declared.get(name)]));
    };
    expect(pick('solo', KEPT)).toEqual(KEPT);
    expect(pick('solo', ACCENTS.solo)).toEqual(ACCENTS.solo);
    expect(pick('nexus', ACCENTS.nexus)).toEqual(ACCENTS.nexus);
  });

  it('removes the card shadow and draws a 1 px white edge at 6 % in the dark theme', () => {
    expect(color('solo', 'dark', '--pos-shadow-color')).toBe('transparent');
    expect(color('solo', 'dark', '--pos-edge')?.replace(/\s+/g, ' ')).toBe('rgb(255 255 255 / .06)');
  });
});

// Every module of dashboard/src/ui/ outside the tests, read as source text: a sheet can live inside a component module.
const SHEETS = readdirSync(new URL('./', import.meta.url), { recursive: true, encoding: 'utf8' })
  .filter((file) => file.endsWith('.ts') && !file.endsWith('.test.ts'))
  .sort();

// Replaced by run-summary.ts in 5.7, with no exception left in the check above.
const RUN_TIMELINE_MODULES = ['run-timeline.ts', 'timeline-chart.ts'];

// The "Ancien" column of "Correspondance des anciens jetons" in design.md.
const OLD_TOKENS = [
  'ink', 'muted', 'bg', 'surface', 'line', 'line-strong',
  'accent', 'accent-strong', 'accent-tint', 'ok', 'err', 'err-tint', 'r',
  's1', 's2', 's3', 's4', 's6', 's8', 'fs-sm', 'fs-body', 'fs-lg', 'fs-xl',
  'font', 'mono', 'ease-out', 'edition-accent', 'edition-accent-strong', 'edition-accent-tint',
];
const OLD_TOKEN = new RegExp(String.raw`(?<![\w-])--(?:${OLD_TOKENS.join('|')})(?![\w-])`, 'g');

const HEX = /#[0-9a-f]{3,8}\b/gi;

function source(file: string): string {
  return readFileSync(new URL(`./${file}`, import.meta.url), 'utf8');
}

// Bodies of the rules whose selector names a form field. In a module the regex also matches TypeScript blocks:
// they hold no --pos-line-strong, so they pass. `.name-input` matches on purpose: its hover rule borders a field.
function fieldRules(file: string): string[] {
  const text = source(file).replace(/\/\*[\s\S]*?\*\//g, '');
  return [...text.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
    .filter((rule) => /\b(input|select|textarea)\b/.test(rule[1]!))
    .map((rule) => rule[2]!);
}

describe('Stylesheets of the components and pages', () => {
  it.each(SHEETS)('reads no token of before Positronic in %s', (file) => {
    expect(source(file).match(OLD_TOKEN) ?? []).toEqual([]);
  });

  it.each(SHEETS)('declares no hexadecimal colour in %s', (file) => {
    expect(source(file).match(HEX) ?? []).toEqual([]);
  });

  it.each([...SHEETS, '../../positronic.css'])('borders no form field with --pos-line-strong in %s', (file) => {
    expect(fieldRules(file).filter((body) => body.includes('--pos-line-strong'))).toEqual([]);
  });

  // Scenario "Durations read from the tokens": the --pos-dur-* declarations of positronic.css hold the literals.
  it.each([...SHEETS, '../../positronic.css'])('writes no literal 160, 250 or 600 ms duration in %s', (file) => {
    const text = source(file).replace(/\/\*[\s\S]*?\*\//g, '').replace(/--pos-dur-[\w-]+\s*:[^;]*;/g, '');
    expect(text.match(/\b(160|250|600)ms\b/g) ?? []).toEqual([]);
  });

  // Scenario "Layers read from the tokens": every z-index reads a --pos-z-* token.
  it.each([...SHEETS, '../../positronic.css'])('writes no number as z-index in %s', (file) => {
    const text = source(file).replace(/\/\*[\s\S]*?\*\//g, '');
    expect(text.match(/z-index\s*:\s*\d[^;]*/g) ?? []).toEqual([]);
  });

  it('stacks the skip link on --pos-z-skip-link', () => {
    const bodies = [...stylesheet().matchAll(/([^{}]+)\{([^{}]*)\}/g)]
      .filter((rule) => rule[1]!.trim() === '.skip-link')
      .map((rule) => rule[2]!);
    expect(bodies.join('\n')).toMatch(/z-index\s*:\s*var\(--pos-z-skip-link\)/);
  });

  it('borders the fields of the Servers, editor, Backlog, board and requests sheets with --pos-field-border', () => {
    const files = [
      'servers-page-style.ts', 'workflow-editor-style.ts', 'backlog-page-style.ts',
      'board-page-style.ts', 'requests-page-style.ts',
    ];
    const bordered = (file: string) => fieldRules(file).some((body) => body.includes('var(--pos-field-border)'));
    expect(Object.fromEntries(files.map((file) => [file, bordered(file)]))).toEqual(
      Object.fromEntries(files.map((file) => [file, true])),
    );
  });

  it('reads every module of the directory, the run summary and the workflow graph included', () => {
    expect(SHEETS).toEqual(expect.arrayContaining(['run-summary.ts', 'positronic/sheet.ts', 'workflow-graph.ts']));
  });

  it.each(RUN_TIMELINE_MODULES)('no longer ships %s, replaced by the run summary', (file) => {
    expect(SHEETS).not.toContain(file);
    expect(existsSync(new URL(`./${file}`, import.meta.url))).toBe(false);
  });

  it('keeps only the Edition type in theme.ts, without TOKENS nor EDITION_ACCENT', async () => {
    const theme: Record<string, unknown> = await import('./theme');
    expect(Object.keys(theme)).toEqual([]);
  });
});
