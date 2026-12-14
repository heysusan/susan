// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';

// Style rules of the sheet, those nested in @media rules included.
function styleRules(rules: CSSRuleList): CSSStyleRule[] {
  return Array.from(rules).flatMap((rule) => {
    if (rule instanceof CSSStyleRule) return [rule];
    if (rule instanceof CSSMediaRule) return styleRules(rule.cssRules);
    return [];
  });
}

// The module is imported in each test, so that its absence fails the test, not the file.
async function rulesFor(selector: string): Promise<CSSStyleRule[]> {
  const module = './sheet';
  const { POSITRONIC_SHEET } = (await import(/* @vite-ignore */ module)) as { POSITRONIC_SHEET: CSSStyleSheet };
  return styleRules(POSITRONIC_SHEET.cssRules).filter((rule) =>
    rule.selectorText.split(',').some((part) => part.trim() === selector),
  );
}

describe('POSITRONIC_SHEET', () => {
  it('gives a pos-button a target of at least 36 px high', async () => {
    const heights = (await rulesFor('.pos-button')).map((rule) => rule.style.getPropertyValue('min-height'));

    expect(heights).toContain('36px');
  });

  it('scales a pos-button pressed with the pointer to 0.97 in --pos-dur-press (160 ms) on --pos-ease-out', async () => {
    const pressed = await rulesFor('.pos-button:active:not(:focus-visible)');
    const transitions = (await rulesFor('.pos-button')).map((rule) => rule.style.getPropertyValue('transition'));

    expect(pressed.map((rule) => rule.style.getPropertyValue('transform'))).toContain('scale(0.97)');
    expect(transitions.some((value) => /transform\s+var\(--pos-dur-press\)\s+var\(--pos-ease-out\)/.test(value))).toBe(true);
  });

  // Requirement "Cartes de chiffres de l'accueil": each card has an icon box of 45 px.
  it('lays out a pos-stat card and sizes its pos-icon box with --pos-icon-box-stat', async () => {
    const icons = await rulesFor('.pos-stat .pos-icon');

    expect(await rulesFor('.pos-stat')).not.toHaveLength(0);
    expect(icons.map((rule) => rule.style.getPropertyValue('width'))).toContain('var(--pos-icon-box-stat)');
    expect(icons.map((rule) => rule.style.getPropertyValue('height'))).toContain('var(--pos-icon-box-stat)');
  });

  // Scenario "Aucun échec": the icon box keeps the accent tint and the accent glyph.
  it('keeps a pos-icon box on --pos-accent-tint with its glyph in --pos-accent when no failure is counted', async () => {
    const rules = await rulesFor('.pos-icon');

    expect(rules.map((rule) => rule.style.getPropertyValue('background'))).toContain('var(--pos-accent-tint)');
    expect(rules.map((rule) => rule.style.getPropertyValue('color'))).toContain('var(--pos-accent)');
  });

  // Scenario "Un échec": the icon box turns to the error tint and the error glyph.
  it('turns a pos-icon box with data-tone="alert" to --pos-err-tint with its glyph in --pos-err', async () => {
    const rules = await rulesFor('.pos-icon[data-tone="alert"]');

    expect(rules.map((rule) => rule.style.getPropertyValue('background'))).toContain('var(--pos-err-tint)');
    expect(rules.map((rule) => rule.style.getPropertyValue('color'))).toContain('var(--pos-err)');
  });

  // Scenario "Connexion perdue": "peut-être périmé" shows under the figure in --pos-muted.
  it('writes the pos-stale mention of a card in --pos-muted', async () => {
    const colors = (await rulesFor('.pos-stale')).map((rule) => rule.style.getPropertyValue('color'));

    expect(colors).toContain('var(--pos-muted)');
  });

  // Scenario "Cibles de 36 px": the pos-button and pos-chip classes carry min-height: 36px.
  it('gives a pos-chip a target of at least 36 px high', async () => {
    const heights = (await rulesFor('.pos-chip')).map((rule) => rule.style.getPropertyValue('min-height'));

    expect(heights).toContain('36px');
  });

  // Requirement "Jetons Positronic": a control takes the control radius.
  it('rounds a pos-chip with --pos-radius-control', async () => {
    const radii = (await rulesFor('.pos-chip')).map((rule) => rule.style.getPropertyValue('border-radius'));

    expect(radii).toContain('var(--pos-radius-control)');
  });

  // Scenario "Appui au pointeur": a chip pressed with the pointer gets the same feedback as a button.
  it('scales a pos-chip pressed with the pointer to 0.97 in --pos-dur-press (160 ms) on --pos-ease-out', async () => {
    const pressed = await rulesFor('.pos-chip:active:not(:focus-visible)');
    const transitions = (await rulesFor('.pos-chip')).map((rule) => rule.style.getPropertyValue('transition'));

    expect(pressed.map((rule) => rule.style.getPropertyValue('transform'))).toContain('scale(0.97)');
    expect(transitions.some((value) => /transform\s+var\(--pos-dur-press\)\s+var\(--pos-ease-out\)/.test(value))).toBe(true);
  });

  // Requirement "Mouvement réduit": the scale of a pressed chip does not animate.
  it('drops the scale of a pressed pos-chip under prefers-reduced-motion: reduce', async () => {
    const module = './sheet';
    const { POSITRONIC_SHEET } = (await import(/* @vite-ignore */ module)) as { POSITRONIC_SHEET: CSSStyleSheet };
    const reduced = Array.from(POSITRONIC_SHEET.cssRules)
      .filter((rule): rule is CSSMediaRule => rule instanceof CSSMediaRule && rule.conditionText.includes('prefers-reduced-motion: reduce'))
      .flatMap((rule) => styleRules(rule.cssRules))
      .filter((rule) => rule.selectorText.split(',').some((part) => part.trim() === '.pos-chip:active:not(:focus-visible)'));

    expect(reduced.map((rule) => rule.style.getPropertyValue('transform'))).toContain('none');
  });

  // Scenario "Filtre par statut": the chosen filter carries aria-pressed="true" and shows it.
  it('paints a pos-chip with aria-pressed="true" in --pos-accent-tint with its text in --pos-accent-strong', async () => {
    const rules = await rulesFor('.pos-chip[aria-pressed="true"]');

    expect(rules.map((rule) => rule.style.getPropertyValue('background'))).toContain('var(--pos-accent-tint)');
    expect(rules.map((rule) => rule.style.getPropertyValue('color'))).toContain('var(--pos-accent-strong)');
  });

  // Requirement "Liste des runs": the status shows as glyph and text, its status-<...> class gives the colour.
  it.each([
    ['status-running', 'var(--pos-accent)'],
    ['status-waiting', 'var(--pos-accent)'],
    ['status-completed', 'var(--pos-ok)'],
    ['status-failed', 'var(--pos-err)'],
    ['status-lost', 'var(--pos-err)'],
    ['status-answered', 'var(--pos-muted)'],
    ['status-cancelled', 'var(--pos-muted)'],
    ['status-pending', 'var(--pos-muted)'],
    ['status-unknown', 'var(--pos-muted)'],
  ])('colours a pos-status with %s in %s', async (css, color) => {
    const rules = [...(await rulesFor(`.pos-status.${css}`)), ...(await rulesFor(`.${css}`))];

    expect(await rulesFor('.pos-status')).not.toHaveLength(0);
    expect(rules.map((rule) => rule.style.getPropertyValue('color'))).toContain(color);
  });
});
