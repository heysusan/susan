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

// The normative list of "Contrastes mesurés (WCAG 2.1)" in design.md.
const TEXT = 4.5;
const FOCUS = 3;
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

describe('Stylesheets of the components and pages', () => {
  it.each(SHEETS)('reads no token of before Positronic in %s', (file) => {
    expect(source(file).match(OLD_TOKEN) ?? []).toEqual([]);
  });

  it.each(SHEETS)('declares no hexadecimal colour in %s', (file) => {
    expect(source(file).match(HEX) ?? []).toEqual([]);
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
