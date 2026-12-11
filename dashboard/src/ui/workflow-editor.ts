import { BehaviorSubject, combineLatest, map, type Observable, switchMap } from 'rxjs';
import type { WorkflowFailure } from '../application/run-workflow';
import type { EditorState, WorkflowEditor } from '../application/workflow-editor';
import type { RunWorkflow } from '../domain/run-workflow';
import {
  addInput, addStep, addTransition, connect, editField, editInput, editMap, editTransition, formatList, formatMap, isInLoopBody, isLoop,
  isTerminal, list, record, removeInput, removeStep, removeTransition, renameStep, setConversation, setInitial, setName, STEP_TYPES,
  stepNames, text, TRACK_SESSION, transitionsOf, typeOf, type Step, type Workflow,
} from '../domain/workflow';
import { h } from './dom';
import { editorServices, newViewer, runWorkflows } from './editor-services';
import { formatTime } from './labels';
import { CODE_ICON, DELETE_ICON, iconLabel, PROPERTIES_ICON } from './positronic/icons';
import { POSITRONIC_SHEET } from './positronic/sheet';
import { ReactiveElement } from './reactive-element';
import { STYLE } from './workflow-editor-style';
import { legendDots, toDot } from './workflow-graph';
import { COPIED, COPY_REFUSED, DRAFT_RESTORED, EMPTY_NAME, GRAPH_NOT_DRAWN, noticeFor, workflowFailure, type Notice } from './workflow-messages';

/** Où en est le chargement du workflow d'un run : une session d'édition est toujours prête. */
type Load = { readonly kind: 'ready' } | { readonly kind: 'loading' } | { readonly kind: 'failed'; readonly reason: WorkflowFailure };

interface View {
  /** `null` tant que le workflow d'un run n'est pas chargé. */
  readonly editor: EditorState | null;
  readonly load: Load;
  readonly notice: Notice | null;
}

/**
 * Ce que l'élément édite : le workflow en cours d'édition de la page, ou celui d'un run consulté en lecture seule.
 * `view` n'est renseigné que dans le second cas ; l'éditeur d'une consultation n'est jamais celui de la session d'édition.
 */
interface Session {
  readonly editor: WorkflowEditor;
  readonly view: RunWorkflow | null;
}

const READY: Load = { kind: 'ready' };

/** La feuille de l'éditeur, construite ici et non dans workflow-editor-style.ts, que des tests sans DOM importent. */
const SHEET = new CSSStyleSheet();
SHEET.replaceSync(STYLE);

type Attrs = Record<string, string>;
type Options = readonly (readonly [value: string, label: string])[];

const flag = (on: boolean, name: string): Attrs => (on ? { [name]: '' } : {});
const pairs = (names: readonly string[]): Options => names.map((n) => [n, n] as const);

/** Valeur d'un champ telle que le formulaire l'affiche : les nombres en texte, les objets en JSON. */
function shown(step: Step, field: string): string {
  const value = step[field];
  return value === undefined || value === null ? '' : typeof value === 'object' ? JSON.stringify(value) : String(value);
}

const labelled = (label: string, control: HTMLElement): HTMLLabelElement => h('label', {}, label, control);

function textInput(key: string, value: string, onChange: (raw: string) => void, attrs: Attrs = {}): HTMLInputElement {
  const el = h('input', { spellcheck: 'false', ...attrs, 'data-key': key, value });
  el.addEventListener('change', () => onChange(el.value));
  return el;
}

function textArea(key: string, value: string, rows: number, onChange: (raw: string) => void): HTMLTextAreaElement {
  const el = h('textarea', { spellcheck: 'false', 'data-key': key, rows: String(rows) }, value);
  el.addEventListener('change', () => onChange(el.value));
  return el;
}

function choice(key: string, options: Options, current: string, onChange: (raw: string) => void, attrs: Attrs = {}): HTMLSelectElement {
  const el = h('select', { ...attrs, 'data-key': key }, ...options.map(([value, label]) => h('option', { value, ...flag(value === current, 'selected') }, label)));
  el.addEventListener('change', () => onChange(el.value));
  return el;
}

/** Liste d'étapes : une cible qui n'existe plus reste visible, marquée absente, au lieu de disparaître. */
function stepChoice(key: string, names: readonly string[], current: string | undefined, withEmpty: boolean, onChange: (raw: string) => void): HTMLSelectElement {
  const missing = current !== undefined && current !== '' && !names.includes(current);
  const options: Options = [...(withEmpty ? [['', '(aucune)'] as const] : []), ...pairs(names), ...(missing ? [[current, `${current} (absente)`] as const] : [])];
  return choice(key, options, current ?? '', onChange);
}

function button(label: string, onClick: () => void, attrs: Attrs = {}, icon?: string): HTMLButtonElement {
  const el = h('button', { type: 'button', ...attrs }, ...(icon === undefined ? [label] : iconLabel(icon, label)));
  el.addEventListener('click', onClick);
  return el;
}

const section = (title: string, control: HTMLElement): HTMLElement => h('h2', { class: 'section' }, title, control);

function cardHead(title: string | HTMLElement, type: string, ...actions: HTMLElement[]): HTMLElement {
  return h('div', { class: 'step-head' }, h('h3', { class: 'step-name' }, title), h('span', { class: 'pill' }, type), h('span', { class: 'actions' }, ...actions));
}

/**
 * <nexus-workflow-editor> : édite un workflow AWF par formulaire et par clic sur son graphe, et en donne le YAML.
 * Un clic sur une étape la sélectionne ; Maj+clic sur une autre étape la définit comme suite, Ctrl ou Cmd+clic comme cible de `on_failure`.
 *
 * Avec l'attribut `run-id`, il montre en lecture seule le workflow de ce run, lu sur le serveur qui l'a produit, avec l'état
 * de ses étapes sur le graphe. Rien n'y est modifiable, et ni le workflow en cours d'édition ni le brouillon du navigateur n'y sont touchés.
 */
export class WorkflowEditorElement extends ReactiveElement<View> {
  static observedAttributes = ['run-id'];
  static override sheets = [POSITRONIC_SHEET, SHEET];

  /** Les onglets de la troisième colonne, gardés d'un rendu à l'autre : l'onglet choisi reste affiché. */
  private readonly tabs = Object.assign(h('pos-tabs' as 'div', { selected: 'properties' }), {
    tabs: [{ id: 'properties', label: 'Propriétés', icon: PROPERTIES_ICON }, { id: 'yaml', label: 'YAML', icon: CODE_ICON }],
  });

  private readonly notice$ = new BehaviorSubject<Notice | null>(null);
  private noticeTimer: ReturnType<typeof setTimeout> | undefined;
  /** Texte saisi dans la zone YAML et pas encore chargé : un nouveau rendu ne l'écrase pas. */
  private draft: string | null = null;
  private lastYaml = '';
  private lastDot = '';
  private graph: Element | null = null;
  private legend: Element[] | null = null;
  private legendLoading = false;
  private legendOpen = false; // la légende est une référence : elle reste repliée tant qu'on ne l'ouvre pas
  /** Dernier message affiché : l'animation d'entrée ne se joue qu'à son apparition, pas à chaque rendu qui le recrée. */
  private shownNotice: Notice | null = null;
  /** Nœud du graphe qui a le focus clavier : il le retrouve quand le SVG est remplacé. */
  private nodeFocus: string | null = null;
  private swapping = false;
  /** Champ qui doit recevoir le focus au prochain rendu (le nom d'une étape qu'on vient d'ajouter). */
  private pendingFocus: string | null = null;

  constructor() {
    super();
    this.addEventListener('keydown', (e) => this.shortcut(e));
  }

  private session: Session | null = null;

  private get editor(): WorkflowEditor {
    return (this.session ??= { editor: editorServices().editor, view: null }).editor;
  }

  /** Vrai quand l'élément montre le workflow d'un run : rien n'y est modifiable. */
  private get readOnly(): boolean {
    return this.session?.view != null;
  }

  attributeChangedCallback(): void {
    this.session = null;
    this.restart();
  }

  protected state$(): Observable<View> {
    const runId = this.getAttribute('run-id');
    if (runId === null || runId === '') {
      this.session = { editor: editorServices().editor, view: null };
      return combineLatest([this.session.editor.state$(), this.notice$]).pipe(map(([editor, notice]): View => ({ editor, load: READY, notice })));
    }
    return runWorkflows()
      .execute(runId)
      .pipe(
        switchMap((view) => {
          if (view.kind !== 'ready') {
            return this.notice$.pipe(map((notice): View => ({ editor: null, load: view, notice })));
          }
          const session: Session = { editor: newViewer(view.value.workflow), view: view.value };
          this.session = session;
          return combineLatest([session.editor.state$(), this.notice$]).pipe(map(([editor, notice]): View => ({ editor, load: READY, notice })));
        }),
      );
  }

  override connectedCallback(): void {
    super.connectedCallback();
    if (!this.hasAttribute('run-id') && this.editor.takeRestored()) {
      this.notify(DRAFT_RESTORED, 6000);
    }
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    clearTimeout(this.noticeTimer);
  }

  protected render({ editor: state, load, notice }: View): void {
    if (state === null) {
      this.renderWaiting(load);
      return;
    }
    const focused = (this.root.activeElement as HTMLElement | null)?.dataset['key'];
    const scroll = { form: this.scrollOf('.form'), graph: this.scrollOf('.graph-view') };
    if (state.yaml !== this.lastYaml) {
      this.draft = null;
      this.lastYaml = state.yaml;
    }
    const fresh = notice !== null && notice !== this.shownNotice;
    this.shownNotice = notice;
    const added = this.pendingFocus;
    this.pendingFocus = null;
    this.swapping = true; // le retrait des nœuds n'est pas un départ du focus
    this.tabs.replaceChildren(h('div', { slot: 'properties' }, this.form(state)), h('div', { slot: 'yaml' }, this.yamlCard(state)));
    this.root.replaceChildren(
      h('div', { class: 'columns' }, this.card(this.controls(state), this.stepList(state)), this.graphCard(state, notice, fresh), h('div', { class: 'properties' }, this.tabs)),
    );
    this.swapping = false;
    this.restore('.form', scroll.form);
    this.restore('.graph-view', scroll.graph);
    const wanted = added ?? focused;
    if (wanted !== undefined) {
      const field = [...this.root.querySelectorAll<HTMLElement>('[data-key]')].find((c) => c.dataset['key'] === wanted);
      field?.focus();
      if (added !== null && field instanceof HTMLInputElement) {
        field.select(); // le nom proposé se remplace en tapant
      }
    }
    this.draw(state);
  }

  private scrollOf(selector: string): [number, number] {
    const el = this.root.querySelector(selector);
    return [el?.scrollTop ?? 0, el?.scrollLeft ?? 0];
  }

  private restore(selector: string, [top, left]: [number, number]): void {
    const el = this.root.querySelector(selector);
    if (el !== null) {
      el.scrollTop = top;
      el.scrollLeft = left;
    }
  }

  // ── Carte « Workflow », ses contrôles, la liste des étapes et le formulaire ──

  /** La carte « Workflow » : ses contrôles dans l'en-tête, le contenu dessous. */
  private card(tools: HTMLElement, body: HTMLElement): HTMLElement {
    return h('section', { class: 'pos-card editor-card' }, h('header', { class: 'pos-card-header' }, h('h2', {}, 'Workflow'), tools), body);
  }

  /** Les contrôles propres à l'éditeur, dans l'en-tête de la carte « Workflow ». */
  private controls({ workflow, canUndo, canRedo }: EditorState): HTMLElement {
    const run = this.session?.view;
    if (run != null) {
      return h('div', { class: 'pos-card-tools controls' }, h('span', { class: 'badge' }, 'Lecture seule'), h('span', { class: 'bar-field' }, `Projet ${run.project}`));
    }
    return h(
      'div',
      { class: 'pos-card-tools controls' },
      h('label', { class: 'bar-field' }, 'Nom', textInput('wf:name', String(workflow.meta['name'] ?? ''), (raw) => this.edit((w) => setName(w, raw)))),
      h('label', { class: 'bar-field' }, 'Étape initiale', choice('wf:initial', pairs(stepNames(workflow)), workflow.initial, (raw) => this.edit((w) => setInitial(w, raw)))),
      button('Nouveau', () => this.reset(), { 'data-key': 'bar:new' }),
      button('+ Étape', () => this.addStep(), { 'data-key': 'bar:add', class: 'primary' }),
    );
  }

  /** Les étapes du workflow, dans l'ordre du YAML ; un clic sélectionne une étape, même en lecture seule. */
  private stepList({ workflow, selected }: EditorState): HTMLElement {
    return h(
      'ul',
      { class: 'step-list', 'aria-label': 'Étapes du workflow' },
      ...stepNames(workflow).map((name) =>
        h('li', {}, button(name, () => this.editor.select(name), { 'data-step': name, ...(name === selected ? { 'aria-current': 'true' } : {}) })),
      ),
    );
  }

  private form({ workflow, selected }: EditorState): HTMLElement {
    const pick = choice('pick', pairs(stepNames(workflow)), selected, (raw) => this.editor.select(raw), { 'aria-label': 'Étape sélectionnée' });
    const readOnly = this.readOnly;
    const body = [
      this.stepCard(workflow, selected),
      section('Inputs', readOnly ? h('span', {}) : button('+ Input', () => this.edit(addInput), { 'data-key': 'inputs:add' })),
      ...workflow.inputs.map((input, i) => this.inputCard(i, input)),
      h('datalist', { id: 'providers' }, ...['claude', 'codex', 'gemini', 'opencode', 'github_copilot', 'mistral_vibe', 'openai_compatible'].map((p) => h('option', { value: p }))),
    ];
    // En lecture seule, un fieldset désactive d'un coup tous les champs des fiches ; le choix de l'étape reste actif pour naviguer.
    return h('aside', { class: readOnly ? 'form ro' : 'form' }, section('Étape sélectionnée', pick), ...(readOnly ? [h('fieldset', { class: 'ro-fields', disabled: '' }, ...body)] : body));
  }

  private inputCard(i: number, input: Workflow['inputs'][number]): HTMLElement {
    const key = (field: string): string => `input:${i}:${field}`;
    const set = (field: string) => (raw: string): void => void this.edit((w) => editInput(w, i, field, raw));
    const required = h('input', { type: 'checkbox', 'data-key': key('required'), ...flag(input['required'] === true, 'checked') });
    required.addEventListener('change', () => this.edit((w) => editInput(w, i, 'required', required.checked)));
    return h(
      'div',
      { class: 'step' },
      cardHead(input.name, input.type ?? 'string', button('Supprimer', () => this.edit((w) => removeInput(w, i)), { 'data-act': 'del-input', 'data-key': `input:${i}:del` }, DELETE_ICON)),
      labelled('Nom', textInput(key('name'), input.name, set('name'))),
      labelled('Type', choice(key('type'), pairs(['string', 'integer', 'boolean']), input.type ?? 'string', set('type'))),
      labelled('Défaut', textInput(key('default'), shown(input, 'default'), set('default'))),
      labelled('Description', textInput(key('description'), shown(input, 'description'), set('description'))),
      labelled('Valeurs autorisées (séparées par des virgules)', textInput(key('enum'), formatList((record(input, 'validation')['enum'] as string[] | undefined) ?? []), set('enum'))),
      h('label', {}, required, 'obligatoire'),
    );
  }

  private stepCard(workflow: Workflow, name: string): HTMLElement {
    const step = workflow.steps[name];
    if (step === undefined) {
      return h('p', { role: 'status' }, "Ce workflow n'a aucune étape. Ajoutez-en une avec « + Étape ».");
    }
    const type = typeOf(step);
    const accent = name === workflow.initial ? 'initial' : isTerminal(step) && text(step, 'status') === 'failure' ? 'failure' : '';
    const key = (field: string): string => `step:${name}:${field}`;
    const set = (field: string) => (raw: string): void => void this.edit((w) => editField(w, name, field, raw));
    const input = (label: string, field: string, attrs: Attrs = {}): HTMLLabelElement => labelled(label, textInput(key(field), shown(step, field), set(field), attrs));
    const area = (label: string, field: string, rows: number): HTMLLabelElement => labelled(label, textArea(key(field), shown(step, field), rows, set(field)));
    const names = stepNames(workflow);
    const pickFrom = (label: string, field: string, withEmpty = true): HTMLLabelElement => labelled(label, stepChoice(key(field), names, text(step, field), withEmpty, set(field)));
    const map = (label: string, field: string): HTMLLabelElement =>
      labelled(`${label}, une paire clé=valeur par ligne`, textArea(key(field), formatMap(record(step, field)), 3, (raw) => void this.edit((w) => editMap(w, name, field, raw))));
    const types = (STEP_TYPES as readonly string[]).includes(type) ? STEP_TYPES : [...STEP_TYPES, type];

    const body: HTMLElement[] = [labelled('Type', choice(key('type'), pairs(types), type, set('type')))];
    if (type === 'terminal') {
      body.push(labelled('Statut', choice(key('status'), pairs(['success', 'failure']), text(step, 'status') ?? 'success', set('status'))));
    } else {
      if (type === 'parallel') {
        body.push(
          labelled('Stratégie', choice(key('strategy'), [['', '(par défaut)'], ...pairs(['all_succeed', 'any_succeed', 'best_effort'])], text(step, 'strategy') ?? '', set('strategy'))),
          input('Exécutions simultanées max', 'max_concurrent', { type: 'number' }),
          labelled('Branches : étapes lancées en parallèle (à définir comme étapes), séparées par des virgules', textInput(key('parallel'), formatList(list(step, 'parallel')), set('parallel'))),
        );
      } else if (isLoop(step)) {
        body.push(
          type === 'while' ? input('Condition (tant que)', 'while') : area('Éléments (liste JSON ou {{.inputs.x}})', 'items', 2),
          input('Itérations max (nombre ou expression)', 'max_iterations'),
          input('Arrêt anticipé (break_when)', 'break_when'),
          labelled("Corps : étapes exécutées à chaque tour, dans l'ordre, séparées par des virgules", textInput(key('body'), formatList(list(step, 'body')), set('body'))),
        );
      } else if (type === 'operation') {
        body.push(input('Opération (ex. github.get_issue)', 'operation'), map('Inputs', 'inputs'));
      } else if (type === 'call_workflow') {
        body.push(input('Workflow appelé', 'workflow'), map('Inputs (enfant = valeur)', 'inputs'), map("Outputs (parent = sortie de l'enfant)", 'outputs'));
      } else if (type === 'agent') {
        body.push(...this.agentFields(workflow, name, step, key, set, input, area, map));
      } else {
        body.push(area('Commande', 'command', 2));
      }
      body.push(input('Timeout (s)', 'timeout', { type: 'number' }));
      body.push(isLoop(step) ? pickFrom('on_complete', 'on_complete') : pickFrom('on_success', 'on_success'));
      body.push(
        step['on_failure'] !== undefined && typeof step['on_failure'] === 'object'
          ? h('p', { class: 'note' }, 'on_failure : objet message/status, à éditer dans le YAML.')
          : pickFrom('on_failure', 'on_failure'),
      );
      body.push(...this.transitions(workflow, name, step, key));
    }
    return h(
      'div',
      { class: `step ${accent}`, 'data-name': name },
      cardHead(
        textInput('step:name', name, (raw) => this.renameStep(name, raw), { class: 'name-input', 'aria-label': "Nom de l'étape" }),
        name === workflow.initial ? `${type} · initiale` : type,
        button('Supprimer', () => this.removeStep(name), { 'data-act': 'del', 'data-key': 'step:del' }, DELETE_ICON),
      ),
      ...body,
    );
  }

  private agentFields(
    workflow: Workflow, name: string, step: Step, key: (f: string) => string, set: (f: string) => (raw: string) => void,
    input: (label: string, field: string, attrs?: Attrs) => HTMLLabelElement, area: (label: string, field: string, rows: number) => HTMLLabelElement,
    map: (label: string, field: string) => HTMLLabelElement,
  ): HTMLElement[] {
    const conversation = typeof step['conversation'] === 'object' && step['conversation'] !== null;
    const resumed = text(record(step, 'conversation') as Step, 'continue_from');
    const session: Options = [
      ['', '(aucune)'], [TRACK_SESSION, 'suivre la session'],
      ...stepNames(workflow).filter((n) => n !== name).map((n) => [n, `reprendre la session de ${n}`] as const),
    ];
    return [
      labelled('Fournisseur', textInput(key('provider'), shown(step, 'provider'), set('provider'), { list: 'providers' })),
      labelled('Mode', choice(key('mode'), [['', 'prompt unique'], ['conversation', 'conversation interactive']], text(step, 'mode') ?? '', set('mode'))),
      ...(text(step, 'mode') === 'conversation' ? [area('Prompt système', 'system_prompt', 2)] : []),
      area('Prompt', 'prompt', 4),
      input('ou fichier de prompt (exclusif avec le prompt)', 'prompt_file'),
      map('Options du fournisseur (model, allowed_tools, dangerously_skip_permissions…)', 'options'),
      labelled('Format de sortie', choice(key('output_format'), [['', '(aucun)'], ...pairs(['json', 'text'])], text(step, 'output_format') ?? '', set('output_format'))),
      labelled('Session', choice(key('conversation'), session, conversation ? (resumed ?? TRACK_SESSION) : '', (raw) => void this.edit((w) => setConversation(w, name, raw)))),
    ];
  }

  private transitions(workflow: Workflow, name: string, step: Step, key: (f: string) => string): HTMLElement[] {
    const transitions = transitionsOf(step);
    if (transitions.length === 0 && !isInLoopBody(workflow, name)) {
      return [];
    }
    return [
      h(
        'div',
        {},
        h('small', {}, "Transitions du corps de boucle (la première dont la condition est vraie s'applique)"),
        ...transitions.map((t, i) =>
          h(
            'div',
            { class: 'trans' },
            labelled('Si (vide = toujours)', textInput(key(`t${i}:when`), shown(t, 'when'), (raw) => void this.edit((w) => editTransition(w, name, i, 'when', raw)))),
            labelled('Aller à', stepChoice(key(`t${i}:goto`), stepNames(workflow), text(t, 'goto'), false, (raw) => void this.edit((w) => editTransition(w, name, i, 'goto', raw)))),
            button('Supprimer', () => this.edit((w) => removeTransition(w, name, i)), { 'data-act': 'del-trans', 'data-key': key(`t${i}:del`) }),
          ),
        ),
        button('+ Transition', () => this.edit((w) => addTransition(w, name)), { 'data-key': key('t:add') }),
      ),
    ];
  }

  // ── Carte du graphe : notice, légende, graphe ; onglet YAML ──────────────

  /** La carte du graphe : « Annuler » et « Rétablir » dans son en-tête, hors lecture seule. */
  private graphCard({ canUndo, canRedo }: EditorState, notice: Notice | null, fresh: boolean): HTMLElement {
    const legend = h('details', { class: 'legend card', ...flag(this.legendOpen, 'open') }, h('summary', {}, 'Légende'), h('div', { class: 'legend-body' }));
    legend.addEventListener('toggle', () => (this.legendOpen = legend.open));
    const run = this.session?.view;
    const tools =
      run == null
        ? [
            h(
              'div',
              { class: 'pos-card-tools controls' },
              button('Annuler', () => this.travel('undo'), { 'data-key': 'bar:undo', title: 'Annuler (Ctrl+Z)', ...flag(!canUndo, 'disabled') }),
              button('Rétablir', () => this.travel('redo'), { 'data-key': 'bar:redo', title: 'Rétablir (Ctrl+Maj+Z)', ...flag(!canRedo, 'disabled') }),
            ),
          ]
        : [];
    return h(
      'section',
      { class: 'pos-card graph-card' },
      h('header', { class: 'pos-card-header' }, h('h2', {}, 'Graphe'), ...tools),
      ...(run == null ? [] : [this.banner(run)]),
      ...(notice === null
        ? []
        : [
            h(
              'div',
              { class: `notice ${notice.kind}${fresh ? ' enter' : ''}`, role: notice.kind === 'err' ? 'alert' : 'status' },
              h('span', {}, notice.text),
              ...(notice.action === undefined ? [] : [button(notice.action.label, notice.action.run, { 'data-key': 'notice:action' })]),
            ),
          ]),
      legend,
      h('p', { class: 'muted' }, run == null ? "Cliquez une étape pour l'éditer. Maj+clic sur une autre étape : suite (on_success, ou on_complete d'une boucle). Ctrl+clic : on_failure." : 'Cliquez une étape pour voir ses champs.'),
      h('div', { class: 'graph-view', role: 'group', 'aria-label': 'Graphe du workflow' }, ...(this.graph === null ? [h('p', { class: 'muted' }, 'Dessin du graphe…')] : [])),
    );
  }

  private yamlCard({ yaml }: EditorState): HTMLElement {
    const run = this.session?.view;
    const area = h('textarea', { class: 'yaml', spellcheck: 'false', 'aria-label': 'YAML du workflow', ...(run == null ? {} : { readonly: '', 'aria-readonly': 'true' }) }, this.draft ?? yaml);
    const dirty = h('span', { class: 'dirty', ...flag(this.draft === null || this.draft === yaml, 'hidden') }, 'Texte modifié, pas encore chargé');
    area.addEventListener('input', () => {
      this.draft = area.value;
      dirty.hidden = area.value === yaml;
    });
    return h('section', { class: 'yaml-card card' }, h('div', { class: 'card-head' }, run == null ? 'YAML généré' : 'YAML de la définition', ...(run == null ? [dirty] : []), h('span', { class: 'spacer' }), ...(run == null ? [button('Charger le YAML', () => this.load(), { 'data-key': 'yaml:load' })] : []), button('Copier', () => void this.copy(area), { 'data-key': 'yaml:copy' })), area);
  }

  /** Dit ce qu'est ce qu'on regarde : la définition actuelle du serveur, pas celle de l'exécution. */
  private banner(run: RunWorkflow): HTMLElement {
    const reached = Object.keys(run.stepStates).length > 0;
    return h(
      'div',
      { class: 'banner', role: 'note' },
      h(
        'p',
        {},
        `Lecture seule. Voici le workflow « ${run.workflowName} » tel que le serveur « ${run.project} » le donne maintenant, lu à ${formatTime(run.retrievedAt)}. `,
        "Il a pu changer depuis l'exécution de ce run : AWF ne garde pas la définition d'un run.",
      ),
      ...(reached ? [h('p', {}, "Sur le graphe, ✓ marque une étape terminée, ✕ une étape en échec et ▶ une étape en cours ; une étape effacée n'a pas été atteinte par ce run.")] : []),
      ...(run.omittedFields.length === 0 ? [] : [h('p', {}, `Champs avancés non affichés : ${run.omittedFields.join(', ')}.`)]),
    );
  }

  /** La carte « Workflow » avec, à la place de l'éditeur, le chargement du workflow d'un run ou la raison de son échec. */
  private renderWaiting(load: Load): void {
    const body =
      load.kind === 'failed'
        ? this.failure(load.reason)
        : h('div', { role: 'status', 'aria-busy': 'true' }, h('p', { class: 'muted' }, 'Chargement du workflow…'));
    this.root.replaceChildren(
      this.card(h('div', { class: 'pos-card-tools controls' }, h('span', { class: 'badge' }, 'Lecture seule')), h('div', { class: 'waiting' }, body)),
    );
  }

  private failure(reason: WorkflowFailure): HTMLElement {
    const m = workflowFailure(reason);
    return h(
      'div',
      { class: 'problem', role: 'alert' },
      h('p', {}, h('strong', {}, m.what)),
      h('p', {}, `${m.why} ${m.todo}`),
      h('p', { class: 'links' }, h('a', { href: './' }, 'Retour au tableau de bord'), ...(m.servers ? [h('a', { href: 'servers' }, 'Voir les serveurs')] : [])),
    );
  }

  /** Dessine le graphe et la légende. Le SVG précédent reste affiché pendant le dessin du suivant. */
  private draw({ workflow, selected }: EditorState): void {
    const dot = toDot(workflow, selected, this.session?.view?.stepStates);
    if (this.legend === null) {
      this.loadLegend();
    } else {
      this.root.querySelector('.legend-body')?.replaceChildren(...this.legend);
    }
    if (this.graph !== null) {
      this.swapGraph(this.graph);
    }
    if (dot === this.lastDot) {
      return;
    }
    this.lastDot = dot;
    editorServices().renderer.render(dot).then(
      (svg) => {
        if (dot !== this.lastDot) {
          return; // un rendu plus récent est en cours
        }
        this.graph = this.interactive(this.parse(svg));
        this.swapGraph(this.graph);
        if (this.notice$.value?.text === GRAPH_NOT_DRAWN) {
          this.notify(null);
        }
      },
      (error: unknown) => {
        this.lastDot = ''; // le prochain rendu retente
        this.failed(error);
      },
    );
  }

  /** Met le SVG dans son conteneur, et rend le focus au nœud qui l'avait avant le remplacement. */
  private swapGraph(svg: Element): void {
    const container = this.root.querySelector('.graph-view');
    if (container === null) {
      return;
    }
    this.swapping = true;
    container.replaceChildren(svg);
    this.swapping = false;
    if (this.nodeFocus !== null) {
      ([...container.querySelectorAll<SVGElement>('[data-key]')].find((n) => n.getAttribute('data-key') === this.nodeFocus))?.focus();
    }
  }

  private loadLegend(): void {
    if (this.legendLoading) {
      return;
    }
    this.legendLoading = true;
    Promise.all(legendDots().map((dot) => editorServices().renderer.render(dot))).then(
      (svgs) => {
        this.legend = svgs.map((svg) => this.parse(svg));
        this.root.querySelector('.legend-body')?.replaceChildren(...this.legend);
      },
      (error: unknown) => {
        this.legendLoading = false;
        this.failed(error);
      },
    );
  }

  private parse(svg: string): Element {
    return new DOMParser().parseFromString(svg, 'image/svg+xml').documentElement;
  }

  /** Le nom d'un nœud est le nom de l'étape (`<title>`) ; celui d'une flèche est « source->cible ». */
  private interactive(svg: Element): Element {
    const selected = this.editor.current.selected;
    svg.querySelectorAll('g.node').forEach((g) => {
      const name = g.querySelector('title')?.textContent ?? '';
      if (name === selected) {
        g.classList.add('sel');
      }
      const key = `node:${name}`;
      g.setAttribute('tabindex', '0');
      g.setAttribute('role', 'button');
      g.setAttribute('aria-label', `Étape ${name}${name === selected ? ', sélectionnée' : ''}`);
      g.setAttribute('data-key', key);
      g.addEventListener('click', (e) => this.clickNode(name, e as MouseEvent));
      g.addEventListener('keydown', (e) => {
        const press = e as KeyboardEvent;
        if (press.key === 'Enter' || press.key === ' ') {
          press.preventDefault();
          this.clickNode(name, press);
        }
      });
      g.addEventListener('focus', () => (this.nodeFocus = key));
      g.addEventListener('blur', () => {
        if (!this.swapping) {
          this.nodeFocus = null;
        }
      });
    });
    svg.querySelectorAll('g.edge').forEach((g) => {
      const from = (g.querySelector('title')?.textContent ?? '').split('->')[0] ?? '';
      g.addEventListener('click', () => this.editor.select(from));
    });
    return svg;
  }

  private clickNode(name: string, e: Pick<MouseEvent, 'shiftKey' | 'ctrlKey' | 'metaKey'>): void {
    const { workflow, selected } = this.editor.current;
    const from = workflow.steps[selected];
    if (!this.readOnly && from !== undefined && name !== selected && !isTerminal(from) && (e.shiftKey || e.ctrlKey || e.metaKey)) {
      this.edit((w) => connect(w, selected, name, e.shiftKey ? 'success' : 'failure'));
    } else {
      this.editor.select(name);
    }
  }

  // ── Actions ──────────────────────────────────────────────────────────────

  private edit(change: (workflow: Workflow) => Workflow): boolean {
    if (this.readOnly) {
      return false; // défense en profondeur : aucun contrôle de modification n'est affiché en lecture seule
    }
    try {
      this.editor.edit(change);
      return true;
    } catch (error) {
      this.failed(error);
      return false;
    }
  }

  /** Ajoute une étape au nom proposé et met le focus sur son champ de nom, prêt à être remplacé. */
  private addStep(): void {
    const names = new Set(stepNames(this.editor.current.workflow));
    let n = names.size + 1;
    while (names.has(`etape-${n}`)) {
      n++;
    }
    const name = `etape-${n}`;
    if (this.edit((w) => addStep(w, name))) {
      this.pendingFocus = 'step:name';
      this.editor.select(name);
    }
  }

  private renameStep(name: string, raw: string): void {
    const to = raw.trim();
    if (to === '') {
      this.notify(EMPTY_NAME);
    } else if (to !== name && this.edit((w) => renameStep(w, name, to))) {
      this.editor.select(to);
      return;
    }
    this.editor.select(name); // le champ reprend le nom d'origine
  }

  /** La suppression ne demande pas de confirmation : elle s'annule, par le bouton du message ou par Ctrl+Z. */
  private removeStep(name: string): void {
    if (this.edit((w) => removeStep(w, name))) {
      this.notify(this.undoable(`L'étape « ${name} » est supprimée. Les liens qui y menaient sont retirés.`), 8000);
    }
  }

  private reset(): void {
    this.editor.reset();
    this.draft = null;
    this.notify(this.undoable("Le workflow d'exemple est chargé."), 8000);
  }

  /** Annule ou rétablit. Un message qui proposait « Annuler » ne dit plus la vérité après : il disparaît. */
  private travel(direction: 'undo' | 'redo'): void {
    if (direction === 'undo') {
      this.editor.undo();
    } else {
      this.editor.redo();
    }
    if (this.notice$.value?.action !== undefined) {
      this.notify(null);
    }
  }

  private undoable(text: string): Notice {
    return {
      kind: 'ok',
      text,
      action: {
        label: 'Annuler',
        run: () => this.travel('undo'),
      },
    };
  }

  /** Ctrl ou Cmd+Z annule, Ctrl ou Cmd+Maj+Z et Ctrl+Y rétablissent, sauf dans un champ, qui garde son propre historique. */
  private shortcut(e: KeyboardEvent): void {
    if (this.readOnly) {
      return;
    }
    const target = e.composedPath()[0];
    if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement || target instanceof HTMLSelectElement) {
      return;
    }
    if (!(e.ctrlKey || e.metaKey) || e.altKey) {
      return;
    }
    const key = e.key.toLowerCase();
    if (key === 'z' && !e.shiftKey) {
      this.travel('undo');
    } else if (key === 'y' || (key === 'z' && e.shiftKey)) {
      this.travel('redo');
    } else {
      return;
    }
    e.preventDefault();
  }

  private load(): void {
    const yaml = this.root.querySelector<HTMLTextAreaElement>('textarea.yaml')?.value ?? '';
    try {
      this.editor.load(yaml);
    } catch (error) {
      this.failed(error);
      return;
    }
    this.draft = null;
    this.notify(this.undoable('Workflow chargé depuis le YAML.'), 8000);
  }

  /** Copie refusée (contexte non sécurisé, permission) : on sélectionne le texte pour que Ctrl+C suffise. */
  private async copy(area: HTMLTextAreaElement): Promise<void> {
    try {
      await navigator.clipboard.writeText(area.value);
      this.notify(COPIED);
    } catch {
      area.select();
      this.notify(COPY_REFUSED);
    }
  }

  /** Affiche le message d'une erreur connue ; une erreur inconnue est un défaut de programmation et remonte. */
  private failed(error: unknown): void {
    const notice = noticeFor(error);
    if (notice === null) {
      throw error;
    }
    if (this.notice$.value?.text !== notice.text) {
      this.notify(notice);
    }
  }

  /** Un message de succès disparaît seul après `ms` ; un message d'erreur reste jusqu'à ce qu'il soit remplacé. */
  private notify(notice: Notice | null, ms = 2500): void {
    clearTimeout(this.noticeTimer);
    this.notice$.next(notice);
    if (notice?.kind === 'ok') {
      this.noticeTimer = setTimeout(() => this.notice$.next(null), ms);
    }
  }
}
