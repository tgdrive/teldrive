import { mkdir, copyFile, readFile, writeFile } from 'node:fs/promises';
import { dirname, resolve } from 'node:path';

const source = resolve(import.meta.dir, '../../openapi/teldrive.openapi.yaml');
const yamlDest = resolve(import.meta.dir, '../public/openapi.yaml');
const jsonDest = resolve(import.meta.dir, '../public/openapi.json');

await mkdir(dirname(yamlDest), { recursive: true });
await copyFile(source, yamlDest);

const rawYaml = await readFile(source, 'utf-8');
const parsed = Bun.YAML.parse(rawYaml);
await writeFile(jsonDest, JSON.stringify(parsed));

console.log(`synced ${source} -> ${yamlDest} and ${jsonDest}`);
