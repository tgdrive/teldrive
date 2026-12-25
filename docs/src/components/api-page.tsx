import { createOpenAPIPage } from 'fumadocs-openapi/ui';

type OpenAPIDoc = Parameters<
  NonNullable<Parameters<typeof createOpenAPIPage>[0]>['loadDocument'] extends
    | ((id: string) => Promise<infer D>)
    | undefined
    ? (doc: D) => void
    : never
>[0];

let clientDocPromise: Promise<OpenAPIDoc> | undefined;

async function loadDocument(): Promise<OpenAPIDoc> {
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
