// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';

// jsdom drops the @starting-style rules from the CSSOM: the text given to replaceSync() is kept per sheet, so that
// the test reads the rules the browser receives. The hook is set before any sheet module is imported.
const sourceOf = new WeakMap<CSSStyleSheet, string>();
const replaceSync = CSSStyleSheet.prototype.replaceSync;
CSSStyleSheet.prototype.replaceSync = function (this: CSSStyleSheet, text: string): void {
  sourceOf.set(this, text);
  replaceSync.call(this, text);
};

// Style rules of the sheets, those nested in @media rules left out: a reduced-motion rule is not the default motion.
function topLevelStyleRules(sheets: readonly CSSStyleSheet[]): CSSStyleRule[] {
  return sheets.flatMap((sheet) => Array.from(sheet.cssRules).filter((rule) => rule instanceof CSSStyleRule));
}

function keyframes(sheets: readonly CSSStyleSheet[]): CSSKeyframesRule[] {
  return sheets.flatMap((sheet) => Array.from(sheet.cssRules).filter((rule) => rule instanceof CSSKeyframesRule));
}

function hasSelector(rule: CSSStyleRule, selector: string): boolean {
  return rule.selectorText.split(',').some((part) => part.trim().replace(/\s+/g, ' ') === selector);
}

// The module is imported in each test, so that its absence or a missing sheet fails the test, not the file.
async function runListSheets(): Promise<CSSStyleSheet[]> {
  const module = './run-list';
  const { RunListElement } = (await import(/* @vite-ignore */ module)) as {
    RunListElement: { sheets?: CSSStyleSheet[] };
  };
  return RunListElement.sheets ?? [];
}

const LIVE_ROW = String.raw`tbody\[data-live\]\s*>\s*tr`;

// Declarations of the @starting-style blocks that target `tbody[data-live] > tr`, written either around the rule
// or nested in it.
function startingStyleOfLiveRows(text: string): string[] {
  const around = new RegExp(String.raw`@starting-style\s*\{\s*${LIVE_ROW}\s*\{([^{}]*)\}`, 'g');
  const nested = new RegExp(String.raw`${LIVE_ROW}\s*\{[^{}]*@starting-style\s*\{([^{}]*)\}`, 'g');
  return [...text.matchAll(around), ...text.matchAll(nested)].map((match) => match[1] ?? '');
}

describe('motion of the run table', () => {
  // Scenario "Durée de l'apparition".
  it('makes a live row appear from zero opacity and a 4 px offset, with a 200 ms transition on --pos-ease-out', async () => {
    const sheets = await runListSheets();
    const text = sheets.map((sheet) => sourceOf.get(sheet) ?? '').join('\n');
    const starts = startingStyleOfLiveRows(text);
    const transitions = topLevelStyleRules(sheets)
      .filter((rule) => hasSelector(rule, 'tbody[data-live] > tr'))
      .map((rule) => rule.style.getPropertyValue('transition'));

    expect(starts.some((block) => /opacity\s*:\s*0\s*(;|$)/.test(block) && /\b4px\b/.test(block))).toBe(true);
    expect(transitions.some((value) => /opacity\s+200ms\s+var\(--pos-ease-out\)/.test(value))).toBe(true);
    expect(transitions.some((value) => /transform\s+200ms\s+var\(--pos-ease-out\)/.test(value))).toBe(true);
  });

  // Scenario "Durée de l'éclat".
  it('animates the background of a flashed row from --pos-accent-tint in --pos-dur-flash (600 ms), ease', async () => {
    const sheets = await runListSheets();
    const animations = topLevelStyleRules(sheets)
      .filter((rule) => rule.selectorText.split(',').some((part) => /tbody\[data-live\]\s*>\s*tr\.flash\b/.test(part)))
      .map((rule) => rule.style.getPropertyValue('animation'))
      .filter((value) => /var\(--pos-dur-flash\)\s+ease(?![-\w])/.test(value));
    const fadingFromTint = keyframes(sheets)
      .filter((rule) =>
        Array.from(rule.cssRules).some(
          (frame) =>
            frame instanceof CSSKeyframeRule &&
            ['from', '0%'].includes(frame.keyText) &&
            /var\(--pos-accent-tint\)/.test(frame.style.getPropertyValue('background') + frame.style.getPropertyValue('background-color')),
        ),
      )
      .map((rule) => rule.name);

    expect(animations.some((value) => fadingFromTint.some((name) => value.split(/\s+/).includes(name)))).toBe(true);
  });
});
