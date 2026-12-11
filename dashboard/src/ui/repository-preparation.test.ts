// @vitest-environment jsdom
import { of, throwError, type Observable } from 'rxjs';
import { beforeEach, describe, expect, it } from 'vitest';
import { GatewayRejectedError } from '../application/errors';
import { RepositoryPreparation, type Committed, type ConfirmedFile, type PreparationGateway } from '../application/repository-preparation';
import type { Readiness } from '../domain/readiness';
import { configurePreparation } from './preparation-services';
import { COMMIT_PREPARATION, PREPARE_REPOSITORY } from './preparation-messages';
import './index';

/** The control starts with a decorative icon, then a label that names it. */
const expectIconFirst = (el: Element): void => {
  const [icon, label] = [...el.children];
  expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]'), el.textContent!).toBe(true);
  expect(icon?.querySelector('svg'), el.textContent!).not.toBeNull();
  expect(label?.textContent?.trim(), el.textContent!).not.toBe('');
};

const notReady: Readiness = {
  repository: 'acme/shop', branch: 'trunk', ready: false,
  checks: [
    { id: 'factory_runtime', ok: true, detail: 'La section « runtime » de .awf/factory.json liste sa stack Compose.', manual: false },
    { id: 'runtime_image', ok: false, detail: "L'image des runs « old » n'est pas celle de la version courante du cluster.", manual: false },
    { id: 'openspec', ok: true, detail: 'OpenSpec est initialisé.', manual: false },
    { id: 'languages', ok: true, detail: 'Le registre des langages .awf/languages.yaml existe.', manual: false },
    { id: 'gitignore', ok: false, detail: "Le fichier .gitignore n'ignore pas /.awf/status/.", manual: false },
  ],
  proposal: [
    { path: '.awf/factory.json', action: 'update', summary: "Remplace l'image des runs." },
    { path: '.gitignore', action: 'update', summary: 'Ajoute /.awf/status/ à la fin du fichier.' },
  ],
};
const ready: Readiness = { ...notReady, ready: true, checks: notReady.checks.map((c) => ({ ...c, ok: true })), proposal: [] };

class FakeGateway implements PreparationGateway {
  answers: Readiness[] = [];
  prepared: readonly ConfirmedFile[][] = [];
  prepareError: Error | null = null;
  readiness = (): Observable<Readiness> => of(this.answers.length > 1 ? this.answers.shift()! : this.answers[0]!);
  prepare = (_: string, files: readonly ConfirmedFile[]): Observable<Committed> => {
    this.prepared = [...this.prepared, [...files]];
    return this.prepareError === null ? of({ branch: 'trunk', commit: 'c0ffee1234' }) : throwError(() => this.prepareError);
  };
}

let gateway: FakeGateway;
beforeEach(() => {
  document.body.replaceChildren();
  gateway = new FakeGateway();
  configurePreparation(new RepositoryPreparation(gateway));
});

const settle = () => new Promise((r) => setTimeout(r, 0));
const text = (n: Node | null | undefined): string => (n?.textContent ?? '').replace(/\s+/g, ' ').trim();

async function element(mode: string, answers: Readiness[]) {
  gateway.answers = answers;
  const el = document.createElement('nexus-repository-preparation');
  el.setAttribute('repository', 'acme/shop');
  el.setAttribute('mode', mode);
  document.body.append(el);
  await settle();
  return el;
}

const button = (el: HTMLElement, label: string): HTMLButtonElement =>
  [...el.shadowRoot!.querySelectorAll('button')].find((b) => text(b) === label)!;

describe('<nexus-repository-preparation>', () => {
  it('says on a lane how many prerequisites lack, next to « Préparer le dépôt »', async () => {
    const el = await element('line', [notReady]);
    expect(text(el.shadowRoot)).toBe('✕ 2 prérequis manquants · Préparer le dépôt');
  });

  it('says on a lane that a ready repository is ready for the cycle, without the trigger', async () => {
    const el = await element('line', [ready]);
    expect(text(el.shadowRoot)).toBe('✓ Prêt pour le cycle');
  });

  it('stays hidden on a card whose repository is ready', async () => {
    expect((await element('when-not-ready', [ready])).hidden).toBe(true);
    configurePreparation(new RepositoryPreparation(gateway)); // a new page: the readiness is read again
    expect((await element('when-not-ready', [notReady])).hidden).toBe(false);
  });

  it('opens an inline panel with each check, glyph and text, and each file of the commit', async () => {
    const el = await element('button', [notReady]);
    const trigger = button(el, PREPARE_REPOSITORY);
    trigger.click();
    await settle();
    const panel = el.shadowRoot!.getElementById(trigger.getAttribute('aria-controls')!)!;
    expect(trigger.getAttribute('aria-expanded')).toBe('true');
    expect(panel.hidden).toBe(false);
    const items = [...panel.querySelectorAll('li')].map(text);
    expect(items[0]).toBe('✓ Satisfait : Section runtime : La section « runtime » de .awf/factory.json liste sa stack Compose.');
    expect(items[1]).toBe("✕ Manquant : Image des runs : L'image des runs « old » n'est pas celle de la version courante du cluster.");
    expect(items).toContain("Modifier .awf/factory.json : Remplace l'image des runs.");
    expect(el.shadowRoot!.activeElement?.tagName).toBe('H3');
  });

  it('commits the proposal, says so, reads the repository again and tells the page', async () => {
    const el = await element('button', [notReady, ready]);
    let prepared = '';
    document.body.addEventListener('nexus-repository-prepared', (e) => (prepared = (e as CustomEvent<string>).detail));
    button(el, PREPARE_REPOSITORY).click();
    await settle();
    expectIconFirst(button(el, COMMIT_PREPARATION));
    expectIconFirst(button(el, 'Annuler'));
    button(el, COMMIT_PREPARATION).click();
    await settle();
    expect(gateway.prepared).toEqual([[{ path: '.awf/factory.json', action: 'update' }, { path: '.gitignore', action: 'update' }]]);
    expect(text(el.shadowRoot!.querySelector('[role="status"]'))).toContain('committée sur trunk (c0ffee12)');
    expect(text(el.shadowRoot)).toContain("il n'y a rien à committer");
    expect(prepared).toBe('acme/shop');
  });

  it('says an outdated preparation committed nothing, and shows the list read again', async () => {
    const el = await element('button', [notReady]);
    gateway.prepareError = new GatewayRejectedError(409, 'preparation_outdated', { title: 't', hint: 'h' });
    button(el, PREPARE_REPOSITORY).click();
    await settle();
    button(el, COMMIT_PREPARATION).click();
    await settle();
    expect(text(el.shadowRoot!.querySelector('[role="alert"]'))).toContain("rien n'a été committé");
    expect(button(el, COMMIT_PREPARATION)).toBeDefined();
  });

  it('closes with « Annuler » and gives the focus back to the trigger', async () => {
    const el = await element('button', [notReady]);
    const trigger = button(el, PREPARE_REPOSITORY);
    trigger.click();
    await settle();
    button(el, 'Annuler').click();
    expect(trigger.getAttribute('aria-expanded')).toBe('false');
    expect(el.shadowRoot!.getElementById(trigger.getAttribute('aria-controls')!)!.hidden).toBe(true);
    expect(el.shadowRoot!.activeElement).toBe(trigger);
    expect(gateway.prepared).toEqual([]);
  });

  it('offers no commit when only a person can fix the repository', async () => {
    const manual: Readiness = { ...notReady, checks: [{ id: 'factory_runtime', ok: false, detail: "Le fichier .awf/factory.json n'est pas un JSON valable.", manual: true }], proposal: [] };
    const el = await element('button', [manual]);
    button(el, PREPARE_REPOSITORY).click();
    await settle();
    expect(button(el, COMMIT_PREPARATION)).toBeUndefined();
    expect(text(el.shadowRoot)).toContain('corrigez-les dans le dépôt');
  });
});
