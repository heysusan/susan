/** A prerequisite of the change cycle, as GET /repositories/{owner}/{repo}/readiness reports it. */
export type ReadinessCheckId = 'factory_runtime' | 'runtime_image' | 'openspec' | 'languages' | 'gitignore';

export interface ReadinessCheck {
  readonly id: ReadinessCheckId;
  readonly ok: boolean;
  /** What the check found, written by the server for the person. */
  readonly detail: string;
  /** A failed check that no proposed file fixes: the person corrects the repository. */
  readonly manual: boolean;
}

export type FileAction = 'create' | 'update';

export interface ProposedFile {
  readonly path: string;
  readonly action: FileAction;
  readonly summary: string;
}

export interface Readiness {
  readonly repository: string;
  readonly branch: string;
  readonly ready: boolean;
  readonly checks: readonly ReadinessCheck[];
  readonly proposal: readonly ProposedFile[];
}

/** The number of prerequisites the repository lacks. */
export const missingCount = (r: Readiness): number => r.checks.filter((c) => !c.ok).length;

/** The refusal codes of a launch that the preparation of the repository answers: its stack or its factory file. */
export const PREPARABLE_REFUSALS: ReadonlySet<string> = new Set([
  'factory_runtime_missing',
  'factory_runtime_invalid',
  'factory_runtime_file_missing',
  'factory_runtime_image_without_files',
]);
