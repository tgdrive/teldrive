import { resolve } from 'node:path';
import { createOpenAPI } from 'fumadocs-openapi/server';

export const openapi = createOpenAPI({
  input: {
    teldrive: resolve(process.cwd(), 'public/openapi.yaml'),
  },
  includeDocument: false,
});
