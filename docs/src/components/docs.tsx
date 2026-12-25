import { useMemo, type ReactNode } from 'react';
import { DocsLayout } from 'fumadocs-ui/layouts/docs';
import { DocsPage, type DocsPageProps } from 'fumadocs-ui/layouts/docs/page';
import { findNeighbour, type Root } from 'fumadocs-core/page-tree';
import { deserializePageTree, type SerializedPageTree } from 'fumadocs-core/source/client';
import { navigate } from 'astro:transitions/client';
import { RootProvider } from 'fumadocs-ui/provider/astro';
import type { AstroProviderProps } from 'fumadocs-core/framework/astro';
import SearchDialog from './search';

export function Docs({
  tree,
  children,
  pathname,
  params,
  page,
}: {
  tree: Root | SerializedPageTree;
  children: ReactNode;
  pathname: string;
  params: AstroProviderProps['params'];
  page?: DocsPageProps;
}) {
  const resolvedTree = useMemo(
    () => (typeof tree === 'object' && '$fumadocs_loader' in tree ? deserializePageTree(tree) : tree),
    [tree],
  );
  const neighbours = useMemo(
    () => findNeighbour(resolvedTree, pathname.replace(/\/$/, '') || '/'),
    [resolvedTree, pathname],
  );

  return (
    <RootProvider
      pathname={pathname}
      params={params}
      navigate={navigate}
      theme={{ enabled: true, attribute: 'class', defaultTheme: 'system', enableSystem: true }}
      search={{ SearchDialog }}
    >
      <DocsLayout
        tree={resolvedTree}
        githubUrl="https://github.com/tgdrive/teldrive"
        themeSwitch={{ enabled: true }}
        nav={{
          title: 'Teldrive',
          url: import.meta.env.BASE_URL,
        }}
        sidebar={{
          defaultOpenLevel: 0,
        }}
      >
        <DocsPage footer={{ items: neighbours }} {...page}>
          {children}
        </DocsPage>
      </DocsLayout>
    </RootProvider>
  );
}
