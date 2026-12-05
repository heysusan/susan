import { instance, type Viz } from '@viz-js/viz';
import { GraphRenderingError } from '../application/errors';
import type { GraphRenderer } from '../application/workflow-ports';

/** Graphviz compilé en WebAssembly (viz-js), chargé au premier dessin. */
export class VizGraphRenderer implements GraphRenderer {
  private viz: Promise<Viz> | null = null;

  async render(dot: string): Promise<string> {
    try {
      this.viz ??= instance();
      return (await this.viz).renderString(dot, { format: 'svg' });
    } catch (error) {
      this.viz = null; // un chargement échoué se retente au dessin suivant
      throw new GraphRenderingError({ cause: error });
    }
  }
}
