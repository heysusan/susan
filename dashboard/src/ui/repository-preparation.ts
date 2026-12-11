import { missingCount, type Readiness } from '../domain/readiness';
import { h } from './dom';
import {
  ACTION_LABEL, CANCEL, CHECK_LABEL, COMMIT_PREPARATION, COMMITTING, committed, loading, MANUAL_ONLY, missing, NOTHING_TO_COMMIT,
  panelTitle, PREPARE_REPOSITORY, preparationFailure, READY_FOR_CYCLE,
} from './preparation-messages';
import { CANCEL_ICON, COMMIT_ICON, iconLabel } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { repositoryPreparation } from './preparation-services';

const SHEET = new CSSStyleSheet();
SHEET.replaceSync(`
:host { display: block; font: 400 var(--pos-fs-sm)/1.5 var(--pos-font); color: var(--pos-ink); }
:host([hidden]) { display: none; }
p, ul { margin: 0; }
.line { display: flex; flex-wrap: wrap; align-items: center; gap: var(--pos-s2); }
.ok { color: var(--pos-ok); }
.ko { color: var(--pos-err); }
.primary { background: var(--pos-accent); border: 1px solid var(--pos-accent); color: var(--pos-on-accent); }
.link { background: none; border: 0; padding: 0; min-height: 24px; font: inherit; font-weight: 500; color: var(--pos-accent);
        text-decoration: underline; cursor: pointer; }
.panel { margin-top: var(--pos-s2); padding: var(--pos-s3); border: 1px solid var(--pos-line-strong);
         border-radius: var(--pos-radius-control); background: var(--pos-paper); display: grid; gap: var(--pos-s3); }
.panel h3 { margin: 0; font-size: var(--pos-fs-body); font-weight: 600; }
.panel h4 { margin: 0; font-size: var(--pos-fs-sm); font-weight: 600; color: var(--pos-muted); }
.panel ul { padding: 0; list-style: none; display: grid; gap: var(--pos-s1); }
.panel code { font-family: var(--pos-mono); }
.actions { display: flex; flex-wrap: wrap; gap: var(--pos-s2); }
.err { color: var(--pos-err); }
.sr-only { position: absolute; width: 1px; height: 1px; margin: -1px; padding: 0; overflow: hidden; clip: rect(0 0 0 0);
           white-space: nowrap; border: 0; }
:focus-visible { outline: 2px solid var(--pos-accent); outline-offset: 2px; }
`);

let panels = 0;

/**
 * <nexus-repository-preparation repository="owner/name" mode="button|line|when-not-ready">: « Préparer le dépôt » and its
 * inline panel, which lists the checks of the repository and the files a commit adds, with « Committer la préparation » and
 * « Annuler ». `line` first says whether the repository is ready for the cycle; `when-not-ready` says nothing for a ready
 * repository, or one whose readiness cannot be read. After a commit, it emits `nexus-repository-prepared` (detail: the
 * repository), bubbling and composed, so that the page reads its board again.
 */
export class RepositoryPreparationElement extends HTMLElement {
  private readonly root = this.attachShadow({ mode: 'open' });
  private readonly line = h('p', { class: 'line' });
  private readonly trigger = h('button', { type: 'button', class: 'pos-chip', 'aria-expanded': 'false' }, PREPARE_REPOSITORY);
  private readonly panel = h('section', { class: 'panel', hidden: '' });
  private readiness: Readiness | null = null;

  constructor() {
    super();
    this.root.adoptedStyleSheets = [POSITRONIC_SHEET, SHEET];
    const id = `preparation-${++panels}`;
    this.panel.id = id;
    this.trigger.setAttribute('aria-controls', id);
    this.trigger.addEventListener('click', () => (this.panel.hidden ? void this.open() : this.close()));
    this.panel.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') this.close();
    });
    this.root.append(this.line, this.panel);
  }

  private get repository(): string {
    return this.getAttribute('repository') ?? '';
  }

  private get mode(): string {
    return this.getAttribute('mode') ?? 'button';
  }

  connectedCallback(): void {
    if (this.mode === 'button') {
      this.line.replaceChildren(this.trigger);
      return;
    }
    if (this.mode === 'when-not-ready') this.hidden = true;
    void this.summarize();
  }

  /** The line of a lane or a card: ready, or how many prerequisites lack, with the trigger. */
  private async summarize(fresh = false): Promise<void> {
    const outcome = await repositoryPreparation().readiness(this.repository, fresh);
    if (outcome.kind === 'failed') {
      this.hidden = this.mode === 'when-not-ready';
      if (!this.hidden) this.line.replaceChildren(this.trigger);
      return;
    }
    const r = outcome.value;
    if (r.ready) {
      this.hidden = this.mode === 'when-not-ready';
      this.line.replaceChildren(h('span', { class: 'ok' }, h('span', { 'aria-hidden': 'true' }, '✓ '), READY_FOR_CYCLE));
      return;
    }
    this.hidden = false;
    this.line.replaceChildren(h('span', { class: 'ko' }, h('span', { 'aria-hidden': 'true' }, '✕ '), missing(missingCount(r))), ' · ', this.trigger);
    this.trigger.className = 'link';
  }

  private async open(): Promise<void> {
    this.trigger.setAttribute('aria-expanded', 'true');
    this.panel.hidden = false;
    this.panel.replaceChildren(h('p', { role: 'status', 'aria-busy': 'true' }, loading(this.repository)));
    await this.read(false, null);
  }

  private close(): void {
    this.panel.hidden = true;
    this.panel.replaceChildren();
    this.trigger.setAttribute('aria-expanded', 'false');
    this.trigger.focus();
  }

  /** Reads the readiness and shows it in the panel, after `notice` when there is one. */
  private async read(fresh: boolean, notice: HTMLElement | null): Promise<void> {
    const outcome = await repositoryPreparation().readiness(this.repository, fresh);
    if (this.panel.hidden) return;
    const heading = h('h3', { tabindex: '-1' }, panelTitle(this.repository));
    if (outcome.kind === 'failed') {
      this.readiness = null;
      this.panel.replaceChildren(heading, ...(notice ? [notice] : []), h('p', { class: 'err', role: 'alert' }, preparationFailure(outcome.reason, outcome.refusal)), this.buttons(false));
    } else {
      this.readiness = outcome.value;
      this.panel.replaceChildren(heading, ...(notice ? [notice] : []), ...this.content(outcome.value), this.buttons(outcome.value.proposal.length > 0));
    }
    if (notice === null) heading.focus();
  }

  private content(r: Readiness): HTMLElement[] {
    const checks = h('ul', {}, ...r.checks.map((c) =>
      h('li', {},
        h('span', { class: c.ok ? 'ok' : 'ko', 'aria-hidden': 'true' }, c.ok ? '✓ ' : '✕ '),
        h('span', { class: 'sr-only' }, c.ok ? 'Satisfait : ' : 'Manquant : '),
        h('strong', {}, CHECK_LABEL[c.id]), ` : ${c.detail}`)));
    const out: HTMLElement[] = [h('h4', {}, 'Prérequis'), checks];
    if (r.proposal.length > 0) {
      out.push(h('h4', {}, `Fichiers du commit sur ${r.branch}`), h('ul', {}, ...r.proposal.map((f) =>
        h('li', {}, h('strong', {}, ACTION_LABEL[f.action]), ' ', h('code', {}, f.path), ` : ${f.summary}`))));
    } else {
      out.push(h('p', {}, r.ready ? NOTHING_TO_COMMIT : MANUAL_ONLY));
    }
    return out;
  }

  private buttons(commit: boolean): HTMLElement {
    const cancel = h('button', { type: 'button', class: 'pos-chip' }, ...iconLabel(CANCEL_ICON, CANCEL));
    cancel.addEventListener('click', () => this.close());
    if (!commit) return h('div', { class: 'actions' }, cancel);
    const submit = h('button', { type: 'button', class: 'pos-button primary' }, ...iconLabel(COMMIT_ICON, COMMIT_PREPARATION));
    submit.addEventListener('click', () => void this.commit(submit, cancel));
    return h('div', { class: 'actions' }, submit, cancel);
  }

  private async commit(submit: HTMLButtonElement, cancel: HTMLButtonElement): Promise<void> {
    if (this.readiness === null) return;
    submit.disabled = cancel.disabled = true;
    submit.setAttribute('aria-busy', 'true');
    submit.querySelector('.pos-label')!.textContent = COMMITTING;
    const outcome = await repositoryPreparation().prepare(this.readiness);
    const notice = outcome.kind === 'committed'
      ? h('p', { role: 'status' }, committed(outcome.value.branch, outcome.value.commit))
      : h('p', { class: 'err', role: 'alert' }, preparationFailure(outcome.reason, outcome.refusal));
    await this.read(true, notice);
    if (outcome.kind === 'committed') {
      if (this.mode !== 'button') void this.summarize();
      this.dispatchEvent(new CustomEvent('nexus-repository-prepared', { detail: this.repository, bubbles: true, composed: true }));
    }
  }
}


declare global {
  interface HTMLElementTagNameMap {
    'nexus-repository-preparation': RepositoryPreparationElement;
  }
}
