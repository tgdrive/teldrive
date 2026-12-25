import { createOpenAPIPage } from 'fumadocs-openapi/ui';

type OpenAPIDoc = Parameters<NonNullable<Parameters<typeof createOpenAPIPage>[0]>['loadDocument'] extends ((id: string) => Promise<infer D>) | undefined ? (doc: D) => void : never>[0];

let clientDocPromise: Promise<OpenAPIDoc> | undefined;

async function loadDocument(): Promise<OpenAPIDoc> {
  if (import.meta.env.SSR) {
    const { readFile } = await import('node:fs/promises');
    const { resolve } = await import('node:path');
    const raw = await readFile(resolve(process.cwd(), 'public/openapi.json'), 'utf-8');
    return JSON.parse(raw) as OpenAPIDoc;
  }

  const base = import.meta.env.BASE_URL.replace(/\/$/, '');
  clientDocPromise ??= fetch(`${base}/openapi.json`).then((res) => {
    if (!res.ok) throw new Error(`Failed to load OpenAPI spec (${res.status})`);
    return res.json() as Promise<OpenAPIDoc>;
  });
  return clientDocPromise;
}

export const OpenAPIPage = createOpenAPIPage({
  loadDocument,
});
