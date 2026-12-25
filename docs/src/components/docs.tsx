import { useMemo, type ReactNode } from 'react';
import { DocsLayout } from 'fumadocs-ui/layouts/docs';
import { DocsPage, type DocsPageProps } from 'fumadocs-ui/layouts/docs/page';
import { findNeighbour, type Root } from 'fumadocs-core/page-tree';
import { deserializePageTree, type SerializedPageTree } from 'fumadocs-core/source/client';
import { navigate } from 'astro:transitions/client';
import { RootProvider } from 'fumadocs-ui/provider/astro';
import type { AstroProviderProps } from 'fumadocs-core/framework/astro';
import SearchDialog from './search';

const base = import.meta.env.BASE_URL.replace(/\/$/, '');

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
      theme={{ enabled: true, attribute: 'class', defaultTheme: 'dark', enableSystem: false }}
      search={{ SearchDialog }}
    >
      <DocsLayout
        tree={resolvedTree}
        githubUrl="https://github.com/tgdrive/teldrive"
        themeSwitch={{ enabled: true }}
        nav={{
          title: (
            <span className="inline-flex items-center gap-2 font-semibold tracking-tight">
              <img src={`${base}/favicon-32x32.png`} alt="" width={20} height={20} className="size-5 rounded-sm" />
              <span>Teldrive</span>
            </span>
          ),
          url: import.meta.env.BASE_URL,
        }}
        sidebar={{
          defaultOpenLevel: 1,
        }}
      >
        <DocsPage breadcrumb={{ enabled: true }} footer={{ items: neighbours }} {...page}>
          {children}
        </DocsPage>
      </DocsLayout>
    </RootProvider>
  );
}
