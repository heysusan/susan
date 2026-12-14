import { definePositronic } from './positronic/define';
import { defineShell } from './shell';
import { WorkflowEditorElement } from './workflow-editor';

export { configureEditor } from './editor-services';
export { configure } from './services';
export { configureRequests } from './requests-services';

defineShell();
definePositronic();
customElements.define('nexus-workflow-editor', WorkflowEditorElement);
