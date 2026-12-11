// @vitest-environment jsdom
import { NEVER, of, throwError, type Observable } from 'rxjs';
import { GatewayRejectedError, GatewayUnreachableError, GraphRenderingError } from '../application/errors';
import { ShowRunWorkflow } from '../application/run-workflow';
import type { RunWorkflow } from '../domain/run-workflow';
import { LocalStorageDraft } from '../infrastructure/local-storage-draft';
import { SAMPLE, WorkflowEditor } from '../application/workflow-editor';
import type { GraphRenderer } from '../application/workflow-ports';
import { JsYamlCodec } from '../infrastructure/workflow-yaml';
import type { RunsGateway } from '../application/ports';
import { RequestsBoard } from '../application/requests';
import { FollowRun, ShowRuns, WatchSource } from '../application/usecases';
import type { AgentRequest } from '../domain/agent-request';
import { MercureConnection } from '../infrastructure/mercure-connection';
import { type EventSourceLike, MercureFeed } from '../infrastructure/mercure-feed';
import { configureEditor } from './editor-services';
import { configure, configureRequests } from './editor-index';

/** The control starts with a decorative icon, then a label that names it. */
const expectIconFirst = (el: Element): void => {
  const [icon, label] = [...el.children];
  expect(icon?.matches('.pos-btn-icon[aria-hidden="true"]'), el.textContent!).toBe(true);
  expect(icon?.querySelector('svg'), el.textContent!).not.toBeNull();
  expect(label?.textContent?.trim(), el.textContent!).not.toBe('');
};

/** Moteur de graphe de test : un nœud par étape et une flèche par lien du DOT, avec les mêmes `<title>` que Graphviz. */
class FakeRenderer implements GraphRenderer {
  calls: string[] = [];
  fail = false;

  async render(dot: string): Promise<string> {
    this.calls.push(dot);
    if (this.fail) {
      throw new GraphRenderingError();
    }
    const nodes = [...dot.matchAll(/^"((?:[^"\\]|\\.)*)" \[/gm)].map((m) => `<g class="node"><title>${m[1]}</title></g>`);
    const edges = [...dot.matchAll(/^"([^"]*)" -> "([^"]*)"/gm)].map((m) => `<g class="edge"><title>${m[1]}&#45;&gt;${m[2]}</title></g>`);
    // Graphviz enveloppe tout dans <g class="graph"> : l'éditeur ne doit pas confondre ce groupe avec son conteneur
    return `<svg xmlns="http://www.w3.org/2000/svg"><g class="graph">${nodes.join('')}${edges.join('')}</g></svg>`;
  }
}

const frame = () => new Promise((r) => requestAnimationFrame(() => r(undefined)));
const settle = async () => {
  await frame();
  await new Promise((r) => setTimeout(r, 0));
  await frame();
};

let renderer: FakeRenderer;
let el: HTMLElement;
let root: ShadowRoot;

async function mount(): Promise<void> {
  renderer = new FakeRenderer();
  configureEditor({ editor: new WorkflowEditor(new JsYamlCodec()), renderer });
  document.body.innerHTML = '<nexus-workflow-editor></nexus-workflow-editor>';
  el = document.body.firstElementChild as HTMLElement;
  root = el.shadowRoot!;
  await settle();
}

const q = <T extends Element>(selector: string): T => root.querySelector<T>(selector)!;
const node = (name: string): Element => [...root.querySelectorAll('g.node')].find((g) => g.querySelector('title')?.textContent === name)!;
const heading = (): string | undefined => {
  const title = root.querySelector('.form .step-name');
  return title?.querySelector('input')?.value ?? title?.textContent ?? undefined;
};
const yaml = (): string => q<HTMLTextAreaElement>('textarea.yaml').value;
const click = (target: Element, init: MouseEventInit = {}) => target.dispatchEvent(new MouseEvent('click', { bubbles: true, ...init }));
const buttonNamed = (label: string): HTMLButtonElement => [...root.querySelectorAll('button')].find((b) => b.textContent === label)!;
const change = (key: string, value: string): void => {
  const control = q<HTMLInputElement>(`[data-key="${key}"]`);
  control.value = value;
  control.dispatchEvent(new Event('change', { bubbles: true }));
};
const notice = (): string | undefined => root.querySelector('.notice')?.textContent ?? undefined;
/** La carte dont l'en-tête est titré « Workflow », et la zone d'outils de cet en-tête. */
const workflowCard = (): Element => {
  const title = [...root.querySelectorAll('header.pos-card-header > h2')].find((t) => t.textContent === 'Workflow');
  expect(title).toBeDefined();
  return title!.closest('.pos-card')!;
};
const workflowTools = (): Element => {
  // jsdom resolves `:scope >` to nothing inside a shadow root: walk the direct children instead.
  const header = [...workflowCard().children].find((e) => e.matches('header.pos-card-header'));
  const tools = [...(header?.children ?? [])].find((e) => e.matches('.pos-card-tools')) ?? null;
  expect(tools).not.toBeNull();
  return tools!;
};
/** The tools zone in the header of a card. */
const toolsOf = (card: Element): Element | null => {
  const header = [...card.children].find((e) => e.matches('header.pos-card-header'));
  return [...(header?.children ?? [])].find((e) => e.matches('.pos-card-tools')) ?? null;
};
/** The three columns of the editor: the children of the element that holds the « Workflow » card. */
const columns = (): Element[] => {
  const holder = workflowCard().parentElement;
  expect(holder, 'the element that holds the three columns').not.toBeNull();
  return [...holder!.children];
};
type Tabs = HTMLElement & { tabs: readonly { id: string; label: string }[] };
const tabsOf = (): Tabs => {
  const tabs = root.querySelector<Tabs>('pos-tabs');
  expect(tabs, 'the <pos-tabs> of the editor').not.toBeNull();
  return tabs!;
};
/** The slot, so the tab, of the <pos-tabs> that holds `selector`. */
const slotOf = (selector: string): string | null => {
  const panel = q(selector).closest('[slot]');
  expect(panel?.parentElement).toBe(tabsOf());
  return panel!.getAttribute('slot');
};

beforeEach(mount);

describe('<nexus-workflow-editor>', () => {
  it('shows the selected step, one node per step and the YAML, inside a shadow root', () => {
    expect(heading()).toBe('start');
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(2);
    expect(root.querySelectorAll('.legend-body svg')).toHaveLength(14);
    expect(yaml()).toContain('command: echo hello');
    expect(document.body.querySelector('textarea')).toBeNull();
  });

  it('selects a step by clicking its node, or its outgoing arrow', async () => {
    click(node('done'));
    await settle();
    expect(heading()).toBe('done');
    click(root.querySelector('g.edge')!);
    await settle();
    expect(heading()).toBe('start');
  });

  it('edits a field from the form and writes it to the YAML', async () => {
    change('step:start:command', 'echo bonjour');
    await settle();
    expect(yaml()).toContain('command: echo bonjour');
  });

  it('keeps the focus on the field that was edited after the form is rebuilt', async () => {
    const name = q<HTMLInputElement>('[data-key="wf:name"]');
    name.focus();
    change('wf:name', 'renommé');
    await settle();
    expect(root.activeElement?.getAttribute('data-key')).toBe('wf:name');
    expect(yaml()).toContain('name: renommé');
  });

  it('connects the selected step with Ctrl+click (on_failure) and Shift+click (on_success)', async () => {
    click(node('done'), { ctrlKey: true });
    await settle();
    expect(yaml()).toMatch(/start:[\s\S]*on_failure: done/);

    click(buttonNamed('+ Étape'));
    await settle();
    expect(heading()).toBe('etape-3');
    click(node('done'), { shiftKey: true });
    await settle();
    expect(yaml()).toMatch(/etape-3:[\s\S]*on_success: done/);
  });

  it('does not connect from a terminal step, it selects the target instead', async () => {
    click(node('done'));
    await settle();
    click(node('start'), { shiftKey: true });
    await settle();
    expect(heading()).toBe('start');
    expect(yaml()).not.toMatch(/done:[\s\S]*on_success/);
  });

  it('refuses a name already in use, says so, and puts the field back', async () => {
    change('step:name', 'done');
    await settle();
    expect(notice()).toContain('« done » existe déjà');
    expect(root.querySelector('.notice')?.getAttribute('role')).toBe('alert');
    expect(heading()).toBe('start');
  });

  it('renames a step from its name field, and refuses an empty name', async () => {
    change('step:name', '  build  ');
    await settle();
    expect(heading()).toBe('build');
    expect(yaml()).toContain('initial: build');
    change('step:name', '');
    await settle();
    expect(notice()).toContain('ne peut pas être vide');
    expect(heading()).toBe('build');
  });

  it('keeps the focus on the button that follows a field when the field is committed with Tab', async () => {
    const name = q<HTMLInputElement>('[data-key="step:name"]');
    name.focus();
    name.value = 'build';
    name.dispatchEvent(new Event('change', { bubbles: true }));
    q<HTMLButtonElement>('[data-key="step:del"]').focus(); // Tab : le navigateur déplace le focus avant le rendu
    await settle();
    expect(root.activeElement?.getAttribute('data-key')).toBe('step:del');
    expect(heading()).toBe('build');
  });

  it('adds a step with a proposed name and puts the focus on its name field', async () => {
    click(buttonNamed('+ Étape'));
    await settle();
    expect(heading()).toBe('etape-3');
    expect(root.activeElement?.getAttribute('data-key')).toBe('step:name');
  });

  it('shows an icon before the label of the delete button of a step and of each tab', async () => {
    expectIconFirst(root.querySelector('[data-act="del"]')!);
    const tabs = root.querySelector('pos-tabs')!.shadowRoot!.querySelectorAll('[role="tab"]');
    expect(tabs).toHaveLength(2);
    tabs.forEach(expectIconFirst);
  });

  it('removes a step without asking, and brings it back with the Annuler button of the message', async () => {
    click(root.querySelector('[data-act="del"]')!);
    await settle();
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(1);
    expect(notice()).toMatch(/« start » est supprimée.*Annuler/);
    click(root.querySelector<HTMLButtonElement>('.notice button')!);
    await settle();
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(2);
    expect(yaml()).toContain('command: echo hello');
    expect(notice()).toBeUndefined();
  });

  it('loads the YAML typed in the text area', async () => {
    const area = q<HTMLTextAreaElement>('textarea.yaml');
    area.value = 'name: autre\nstates:\n  initial: seul\n  seul:\n    type: terminal\n    status: success\n';
    area.dispatchEvent(new Event('input', { bubbles: true }));
    click(buttonNamed('Charger le YAML'));
    await settle();
    expect(heading()).toBe('seul');
    expect(yaml()).toContain('name: autre');
  });

  it('keeps the typed text and the workflow, and says where and what to do, when the YAML cannot be loaded', async () => {
    const area = q<HTMLTextAreaElement>('textarea.yaml');
    area.value = 'a: [';
    area.dispatchEvent(new Event('input', { bubbles: true }));
    click(buttonNamed('Charger le YAML'));
    await settle();
    expect(notice()).toMatch(/à la ligne 2.*n'a pas changé.*Charger le YAML/);
    expect(notice()).not.toMatch(/YAMLException|mark|at /);
    expect(yaml()).toBe('a: [');
    expect(heading()).toBe('start');
  });

  it('explains a YAML that is not a workflow', async () => {
    const area = q<HTMLTextAreaElement>('textarea.yaml');
    area.value = 'just: text';
    click(buttonNamed('Charger le YAML'));
    await settle();
    expect(notice()).toContain('« states » est absente');
  });

  it('says the graph could not be drawn, once, without redrawing in a loop', async () => {
    renderer.fail = true;
    renderer.calls = [];
    change('step:start:on_success', ''); // retirer un lien change le DOT, donc le graphe est redessiné
    await settle();
    await settle();
    expect(notice()).toContain("Le graphe n'a pas pu être dessiné");
    expect(renderer.calls.filter((d) => d.startsWith('digraph{rankdir=TB')).length).toBeLessThanOrEqual(3);
    renderer.fail = false;
    change('step:start:on_success', 'done');
    await settle();
    await settle();
    expect(notice()).toBeUndefined();
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(2);
  });

  it('copies the YAML and confirms, or selects it when the browser refuses', async () => {
    let copied = '';
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (t: string) => void (copied = t) } });
    click(buttonNamed('Copier'));
    await settle();
    expect(copied).toBe(yaml());
    expect(notice()).toBe('YAML copié dans le presse-papiers.');

    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async () => Promise.reject(new Error('denied')) } });
    click(buttonNamed('Copier'));
    await settle();
    expect(notice()).toContain('a refusé la copie');
  });

  it('shows the form of each step type and the loop-body transitions', async () => {
    const area = q<HTMLTextAreaElement>('textarea.yaml');
    area.value = `states:
  initial: loop
  loop:
    type: while
    while: "true"
    body: [probe]
    on_complete: ask
  probe:
    type: step
    command: echo
    transitions:
      - when: x
        goto: ask
  ask:
    type: agent
    provider: claude
    prompt: hi
    options: {model: sonnet}
  par:
    type: parallel
    parallel: [probe]
  sub:
    type: call_workflow
    workflow: other
  op:
    type: operation
    operation: github.get_issue
  end:
    type: terminal
    status: success
`;
    click(buttonNamed('Charger le YAML'));
    await settle();
    const keys = async (name: string): Promise<string[]> => {
      click(node(name));
      await settle();
      return [...root.querySelectorAll('.form [data-key]')].map((c) => c.getAttribute('data-key')!.replace(`step:${name}:`, ''));
    };
    expect(await keys('loop')).toEqual(expect.arrayContaining(['while', 'max_iterations', 'break_when', 'body', 'on_complete']));
    expect(await keys('probe')).toEqual(expect.arrayContaining(['command', 't0:when', 't0:goto']));
    expect(await keys('ask')).toEqual(expect.arrayContaining(['provider', 'mode', 'prompt', 'prompt_file', 'options', 'output_format', 'conversation']));
    expect(await keys('par')).toEqual(expect.arrayContaining(['strategy', 'max_concurrent', 'parallel']));
    expect(await keys('sub')).toEqual(expect.arrayContaining(['workflow', 'inputs', 'outputs']));
    expect(await keys('op')).toEqual(expect.arrayContaining(['operation', 'inputs']));
    expect(await keys('end')).toEqual(expect.arrayContaining(['status']));
  });

  it('adds an input with a form of its own and shows its type', async () => {
    click(buttonNamed('+ Input'));
    await settle();
    expect(root.querySelectorAll('.form .step')).toHaveLength(2);
    change('input:0:enum', 'dev, prod');
    await settle();
    expect(yaml()).toMatch(/inputs:[\s\S]*enum:[\s\S]*- dev[\s\S]*- prod/);
  });

  it('releases its subscription when removed from the page', async () => {
    const { editor } = (await import('./editor-services')).editorServices();
    const before = editor.current;
    el.remove();
    editor.select('done');
    await settle();
    expect(editor.current).not.toBe(before);
    expect(heading()).toBe('start');
  });

  it('undoes and redoes from the header buttons, which are disabled when there is nothing to do', async () => {
    expect(buttonNamed('Annuler').disabled).toBe(true);
    expect(buttonNamed('Rétablir').disabled).toBe(true);
    change('wf:name', 'autre');
    await settle();
    expect(buttonNamed('Annuler').disabled).toBe(false);
    click(buttonNamed('Annuler'));
    await settle();
    expect(yaml()).toContain('name: mon-workflow');
    expect(buttonNamed('Rétablir').disabled).toBe(false);
    click(buttonNamed('Rétablir'));
    await settle();
    expect(yaml()).toContain('name: autre');
  });

  it('undoes with Ctrl+Z outside a field, and leaves the shortcut to a field that has the focus', async () => {
    change('wf:name', 'autre');
    await settle();
    const key = (target: EventTarget, init: KeyboardEventInit) => target.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, composed: true, ...init }));
    key(q('[data-key="wf:name"]'), { key: 'z', ctrlKey: true });
    await settle();
    expect(yaml()).toContain('name: autre');
    key(q('.graph-view'), { key: 'z', ctrlKey: true });
    await settle();
    expect(yaml()).toContain('name: mon-workflow');
    key(q('.graph-view'), { key: 'z', ctrlKey: true, shiftKey: true });
    await settle();
    expect(yaml()).toContain('name: autre');
  });

  it('goes back to the sample with Nouveau, and that can be undone', async () => {
    change('step:start:command', 'echo modifié');
    await settle();
    click(buttonNamed('Nouveau'));
    await settle();
    expect(yaml()).toContain('command: echo hello');
    click(q('[data-key="bar:undo"]'));
    await settle();
    expect(yaml()).toContain('command: echo modifié');
  });

  it('reaches a graph node with the keyboard, selects it with Enter, and keeps the focus on it', async () => {
    const done = node('done');
    expect(done.getAttribute('tabindex')).toBe('0');
    expect(done.getAttribute('role')).toBe('button');
    expect(done.getAttribute('aria-label')).toBe('Étape done');
    (done as SVGElement).focus();
    done.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    await settle();
    expect(heading()).toBe('done');
    expect(root.activeElement?.getAttribute('data-key')).toBe('node:done');
    expect(node('done').getAttribute('aria-label')).toBe('Étape done, sélectionnée');
  });

  it('shows that the YAML text was edited and not loaded yet', async () => {
    const hint = q<HTMLElement>('.dirty');
    expect(hint.hidden).toBe(true);
    const area = q<HTMLTextAreaElement>('textarea.yaml');
    area.value = 'a: b';
    area.dispatchEvent(new Event('input', { bubbles: true }));
    expect(hint.hidden).toBe(false);
    expect(hint.textContent).toContain('pas encore chargé');
  });

  it('draws a placeholder until the first graph arrives', async () => {
    renderer.fail = true;
    document.body.innerHTML = '<nexus-workflow-editor></nexus-workflow-editor>';
    await frame();
    expect(document.body.firstElementChild!.shadowRoot!.querySelector('.graph-view .muted')?.textContent).toBe('Dessin du graphe…');
  });

  it('shows three columns, with « + Étape » in the header of the « Workflow » card and « Annuler » in the header of the graph card (Contrôles de l\'éditeur)', () => {
    const [steps, graph, properties, ...rest] = columns();
    expect(rest).toEqual([]);
    expect(steps).toBe(workflowCard());
    expect(steps!.querySelector('.graph-view')).toBeNull();
    expect(graph!.matches('.pos-card')).toBe(true);
    expect(graph!.querySelector('.graph-view')).not.toBeNull();
    expect(properties!.querySelector('pos-tabs')).toBe(tabsOf());
    expect([...workflowTools().querySelectorAll('button')].map((b) => b.textContent)).toEqual(['Nouveau', '+ Étape']);
    expect([...(toolsOf(graph!)?.querySelectorAll('button') ?? [])].map((b) => b.textContent)).toEqual(['Annuler', 'Rétablir']);
  });

  it('puts the Nom and Étape initiale fields in the header of the « Workflow » card, and gives nothing to a shell slot', () => {
    const tools = workflowTools();
    expect(tools.querySelector('[data-key="wf:name"]')).not.toBeNull();
    expect(tools.querySelector('[data-key="wf:initial"]')).not.toBeNull();
    expect(root.querySelector('[slot="actions"]')).toBeNull();
    expect(root.querySelector('nexus-shell')).toBeNull();
  });

  it('lists the steps in the « Workflow » card, marks the selected one, and selects a step from the list', async () => {
    const entries = (): Element[] => [...workflowCard().querySelectorAll('[data-step]')];
    expect(entries().map((e) => e.getAttribute('data-step'))).toEqual(['start', 'done']);
    expect(entries().map((e) => e.getAttribute('aria-current'))).toEqual(['true', null]);
    click(entries()[1]!);
    await settle();
    expect(heading()).toBe('done');
    expect(entries().map((e) => e.getAttribute('aria-current'))).toEqual([null, 'true']);
  });

  it('puts the properties of the step and the YAML in two tabs of the third column', () => {
    expect(tabsOf().tabs.map((t) => t.label)).toEqual(['Propriétés', 'YAML']);
    const [properties, yamlTab] = tabsOf().tabs.map((t) => t.id);
    expect(slotOf('.form')).toBe(properties);
    expect(slotOf('textarea.yaml')).toBe(yamlTab);
  });

  it('keeps the same tabs, on the tab you chose, when the editor renders again', async () => {
    const tabs = tabsOf();
    const yamlTab = tabs.tabs.find((t) => t.label === 'YAML')!.id;
    tabs.setAttribute('selected', yamlTab);
    change('wf:name', 'autre');
    await settle();
    expect(yaml()).toContain('name: autre');
    expect(tabsOf()).toBe(tabs);
    expect(tabs.getAttribute('selected')).toBe(yamlTab);
  });

  it('adopts the shared Positronic sheet', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    expect(root.adoptedStyleSheets).toContain(POSITRONIC_SHEET);
  });

  it('adopts the sheets of its module, with the shared sheet, by identity, and renders no <style>', async () => {
    const { POSITRONIC_SHEET } = await import('./positronic/sheet');
    const { WorkflowEditorElement } = await import('./workflow-editor');
    expect(WorkflowEditorElement.sheets).toContain(POSITRONIC_SHEET);
    expect(WorkflowEditorElement.sheets.length).toBeGreaterThan(1);
    expect(root.adoptedStyleSheets).toHaveLength(WorkflowEditorElement.sheets.length);
    WorkflowEditorElement.sheets.forEach((sheet, i) => expect(root.adoptedStyleSheets[i]).toBe(sheet));
    expect(root.querySelector('style')).toBeNull();
  });

  it('colours the classes of the graph with --pos-* tokens from its adopted sheets', () => {
    const css = root.adoptedStyleSheets.flatMap((sheet) => [...sheet.cssRules].map((r) => r.cssText)).join('\n');
    for (const cls of ['node-ok', 'node-err', 'node-running', 'node-pending', 'node-selected', 'edge']) {
      expect(css).toMatch(new RegExp(`\\.${cls}(?![\\w-])[^{}]*\\{[^}]*var\\(--pos-`));
    }
  });

  it('turns off spell checking on the fields that hold code', () => {
    expect(q('[data-key="step:start:command"]').getAttribute('spellcheck')).toBe('false');
    expect(q('[data-key="step:name"]').getAttribute('spellcheck')).toBe('false');
  });

  it('animates a message once, when it appears, and not on the renders that follow', async () => {
    click(root.querySelector('[data-act="del"]')!);
    await settle();
    expect(root.querySelector('.notice')!.classList.contains('enter')).toBe(true);
    change('wf:name', 'autre'); // un rendu de plus, le message est toujours là
    await settle();
    expect(root.querySelector('.notice')!.classList.contains('enter')).toBe(false);
  });

  it('drops the removal message when the removal is undone another way', async () => {
    click(root.querySelector('[data-act="del"]')!);
    await settle();
    expect(notice()).toContain('est supprimée');
    click(q('[data-key="bar:undo"]'));
    await settle();
    expect(notice()).toBeUndefined();
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(2);
  });
});

describe('draft', () => {
  it('opens on the draft of the previous session and says so', async () => {
    const saved = 'name: repris\nstates:\n  initial: seul\n  seul:\n    type: terminal\n    status: success\n';
    renderer = new FakeRenderer();
    const drafts = { text: saved as string | null, load() { return this.text; }, save(y: string) { this.text = y; } };
    configureEditor({ editor: new WorkflowEditor(new JsYamlCodec(), SAMPLE, drafts), renderer });
    document.body.innerHTML = '<nexus-workflow-editor></nexus-workflow-editor>';
    root = document.body.firstElementChild!.shadowRoot!;
    await settle();
    expect(heading()).toBe('seul');
    expect(notice()).toContain('Brouillon repris');
    change('wf:name', 'modifié');
    await settle();
    expect(drafts.text).toContain('name: modifié');
  });
});

describe('<nexus-workflow-editor run-id> : the workflow of a run, read only', () => {
  const definition: RunWorkflow = {
    workflow: {
      meta: { name: 'deploy', version: '1.0.0' }, inputs: [{ name: 'target', type: 'string', default: 'dev' }], initial: 'build',
      steps: { build: { type: 'step', command: 'make', on_success: 'ship' }, ship: { type: 'step', command: 'push', on_success: 'done' }, done: { type: 'terminal', status: 'success' } },
    },
    project: 'park', workflowName: 'deploy', retrievedAt: new Date('2026-10-27T09:00:00Z'), omittedFields: ['capture'],
    stepStates: { build: 'completed', ship: 'failed' },
  };
  const DRAFT_KEY = 'nexus-workflow-editor-draft';

  async function mountRun(result: Observable<RunWorkflow> = of(definition)): Promise<void> {
    renderer = new FakeRenderer();
    configureEditor({
      editor: new WorkflowEditor(new JsYamlCodec(), SAMPLE, new LocalStorageDraft()),
      renderer,
      runWorkflows: new ShowRunWorkflow({ workflowOf: () => result }),
    });
    document.body.innerHTML = '<nexus-workflow-editor run-id="r1"></nexus-workflow-editor>';
    el = document.body.firstElementChild as HTMLElement;
    root = el.shadowRoot!;
    await settle();
  }

  beforeEach(() => window.localStorage.clear());

  it('shows the workflow of the run, says it is read only and which server it was read on, and says it may have changed', async () => {
    await mountRun();
    expect(heading()).toBe('build');
    const tools = workflowTools();
    expect(tools.querySelector('.badge')!.textContent).toBe('Lecture seule');
    expect(tools.textContent).toContain('Projet park');
    expect(root.querySelector('[slot="actions"]')).toBeNull();
    expect(root.querySelector('nexus-shell')).toBeNull();
    const banner = q('.banner').textContent!;
    expect(banner).toContain('« deploy »');
    expect(banner).toContain('« park »');
    expect(banner).toContain("Il a pu changer depuis l'exécution de ce run");
    expect(banner).toContain('Champs avancés non affichés : capture');
    expect(banner).toContain('✓ marque une étape terminée');
  });

  it('offers no control that changes anything', async () => {
    await mountRun();
    expect([...root.querySelectorAll('button')].map((b) => b.textContent).filter((l) => ['Annuler', 'Rétablir', 'Nouveau', '+ Étape', 'Charger le YAML', '+ Input', '+ Transition'].includes(l!))).toEqual([]);
    expect(root.querySelector('fieldset.ro-fields')!.hasAttribute('disabled')).toBe(true);
    expect(q<HTMLTextAreaElement>('textarea.yaml').readOnly).toBe(true);
    expect(root.querySelector('.dirty')).toBeNull();
    expect(buttonNamed('Copier')).toBeTruthy();
  });

  it('keeps the choice of the step enabled, to move through the workflow', async () => {
    await mountRun();
    const pick = q<HTMLSelectElement>('[data-key="pick"]');
    expect(pick.closest('fieldset')).toBeNull();
    pick.value = 'ship';
    pick.dispatchEvent(new Event('change', { bubbles: true }));
    await settle();
    expect(heading()).toBe('ship');
    expect(q<HTMLInputElement>('[data-key="step:ship:command"]').value).toBe('push');
  });

  it('draws the graph with the state of each step of the run', async () => {
    await mountRun();
    const dot = renderer.calls.filter((d) => d.startsWith('digraph{rankdir=TB')).at(-1)!;
    expect(dot).toContain('label="build  ✓"');
    expect(dot).toContain('label="ship  ✕"');
    expect(root.querySelectorAll('.graph-view g.node')).toHaveLength(3);
  });

  it('selects a step by clicking its node, and never links steps with Shift or Ctrl+click', async () => {
    await mountRun();
    const yamlBefore = yaml();
    click(node('ship'), { shiftKey: true });
    await settle();
    expect(heading()).toBe('ship');
    click(node('build'), { ctrlKey: true });
    await settle();
    expect(heading()).toBe('build');
    expect(yaml()).toBe(yamlBefore);
  });

  it('ignores the shortcuts of the editor, and a change event on a disabled field changes nothing', async () => {
    await mountRun();
    const yamlBefore = yaml();
    root.querySelector('.graph-view')!.dispatchEvent(new KeyboardEvent('keydown', { key: 'z', ctrlKey: true, bubbles: true, composed: true }));
    change('step:build:command', 'echo hacked');
    await settle();
    expect(yaml()).toBe(yamlBefore);
    expect(yaml()).toContain('command: make');
  });

  it('leaves the draft saved in the browser, and the workflow being edited, exactly as they were', async () => {
    const draft = 'name: mon brouillon\nstates:\n  initial: a\n  a:\n    type: terminal\n    status: success\n';
    window.localStorage.setItem(DRAFT_KEY, draft);
    await mountRun();
    const editing = (await import('./editor-services')).editorServices().editor;
    const before = editing.current;
    click(node('ship'));
    click(node('build'), { shiftKey: true });
    change('step:build:command', 'echo x');
    await settle();
    expect(window.localStorage.getItem(DRAFT_KEY)).toBe(draft);
    expect(editing.current).toBe(before);
    expect(editing.takeRestored()).toBe(true); // la reprise du brouillon est encore à annoncer sur la page d'édition
  });

  it('shows a waiting message while the workflow loads', async () => {
    await mountRun(NEVER);
    expect(q('[role=status]').textContent).toContain('Chargement du workflow');
    expect(root.querySelector('.form')).toBeNull();
  });

  it('puts the « Lecture seule » badge in the header of the « Workflow » card while the workflow loads, and gives nothing to a shell slot', async () => {
    await mountRun(NEVER);
    expect(workflowTools().querySelector('.badge')!.textContent).toBe('Lecture seule');
    expect(workflowCard().querySelector('[role=status]')).not.toBeNull();
    expect(root.querySelector('style')).toBeNull();
    expect(root.querySelector('[slot="actions"]')).toBeNull();
    expect(root.querySelector('nexus-shell')).toBeNull();
  });

  it.each([
    [new GatewayRejectedError(409, 'run_has_no_server'), "n'est pas consultable", 'dossier d\'états', true],
    [new GatewayRejectedError(409, 'run_has_no_server', null, { detail: 'The run comes from the workflow operator, which keeps no workflow definition, and the dashboard does not hold the file of this workflow.' }), "n'est pas consultable", 'ne détient pas', false],
    [new GatewayRejectedError(409, 'server_not_registered'), "n'est pas consultable", "n'est plus enregistré", true],
    [new GatewayRejectedError(404, 'workflow_not_found'), 'ne connaît plus ce workflow', 'renommé ou supprimé', false],
    [new GatewayRejectedError(502, 'server_unreachable'), 'ne répond pas', 'pas awf serve', true],
    [new GatewayRejectedError(404, 'run_not_found'), "n'a pas été trouvé", 'historique', false],
    [new GatewayUnreachableError(), "n'a pas pu être chargé", 'ne répond pas', false],
  ] as const)('says what happened, why and what to do for %#', async (error, what, why, servers) => {
    await mountRun(throwError(() => error));
    const text = q('[role=alert]').textContent!;
    expect(text).toContain(what);
    expect(text).toContain(why);
    expect([...root.querySelectorAll('.problem a')].map((a) => a.textContent)).toEqual(servers ? ['Retour au tableau de bord', 'Voir les serveurs'] : ['Retour au tableau de bord']);
    expect(text).not.toMatch(/run_has_no_server|server_unreachable|HTTP|\b[45]\d\d\b|does not hold|opérateur|operator/);
    expect(root.querySelector('.form')).toBeNull();
  });
});

describe('the editor bundle with its shell', () => {
  /** EventSource double, built by a counted factory. */
  class FakeEventSource implements EventSourceLike {
    static created: FakeEventSource[] = [];
    readyState = 1;
    onopen: ((e: Event) => void) | null = null;
    onerror: ((e: Event) => void) | null = null;
    constructor(readonly url: string) { FakeEventSource.created.push(this); }
    addEventListener(): void {}
    close(): void {}
  }

  const deadline = new Date('2026-11-02T10:00:00Z');
  const openRequest: AgentRequest = {
    id: 'q1', itemId: 'item-1', runId: 'run-1', kind: 'decision', question: 'Question', options: ['A', 'B'], recommended: 'A', resumeStep: 'check',
    sequence: 1, state: 'open', response: null, deadline, overdue: false,
  };

  beforeEach(() => {
    // jsdom n'a pas matchMedia, que le shell lit pour son tiroir : aucune requête ne correspond
    vi.stubGlobal('matchMedia', (query: string) =>
      ({ matches: false, media: query, onchange: null, addEventListener: () => undefined, removeEventListener: () => undefined }) as unknown as MediaQueryList);
  });

  afterEach(() => {
    document.body.innerHTML = '';
    vi.unstubAllGlobals();
  });

  it('registers the Positronic elements, among them <pos-tabs>', () => {
    expect(customElements.get('pos-tabs')).toBeDefined();
  });

  it('registers the sources card, and shows the counter of the shell over the single realtime connection of the page (Une connexion par page)', async () => {
    FakeEventSource.created = [];
    const runs: RunsGateway = { list: () => of({ runs: [], total: 0 }), get: () => NEVER, source: () => of({ state: 'available', lastSyncAt: null, sources: [] }) };
    const connection = new MercureConnection('/hub', (url) => new FakeEventSource(url), () => 0);
    const feed = new MercureFeed(connection);
    const runRequests = { listAll: () => of([]) };
    configure({
      showRuns: new ShowRuns(runs, feed, runRequests), followRun: new FollowRun(runs, feed, runRequests), watchSource: new WatchSource(runs, feed),
      clock: { now: () => deadline }, realtime: connection,
    });
    configureRequests(new RequestsBoard({ listOpen: () => of([openRequest]), answer: () => NEVER, resume: () => NEVER }));
    configureEditor({ editor: new WorkflowEditor(new JsYamlCodec()), renderer: new FakeRenderer() });
    document.body.innerHTML =
      '<nexus-shell current="editor" fill><main id="contenu" tabindex="-1"><nexus-workflow-editor></nexus-workflow-editor></main></nexus-shell>';
    await settle();

    expect(customElements.get('nexus-source-status')).toBeDefined();
    const shell = document.body.querySelector('nexus-shell')!.shadowRoot!;
    expect(shell.querySelector('aside nexus-source-status')?.shadowRoot).not.toBeNull();
    expect(FakeEventSource.created.map((es) => es.url)).toEqual(['/hub?match=%2Fruns&match=%2Frequests&match=%2Fitems']);
    FakeEventSource.created[0]!.onopen!(new Event('open'));
    await settle();
    expect(shell.querySelector('a[href="editor"]')!.getAttribute('aria-current')).toBe('page');
    expect(shell.querySelector('a[href="requests"] .count')?.textContent).toBe('1');
  });
});
