import { Suspense, type ComponentProps } from 'react';
import type { SerializedPageTree } from 'fumadocs-core/source/client';
import type { AstroProviderProps } from 'fumadocs-core/framework/astro';
import type { DocsPageProps } from 'fumadocs-ui/layouts/docs/page';
import { Docs } from './docs';
import { OpenAPIPage } from './api-page';

export function OpenAPIDocs({
  tree,
  pathname,
  params,
  title,
  description,
  page,
  props,
}: {
  tree: SerializedPageTree;
  pathname: string;
  params: AstroProviderProps['params'];
  title?: string;
  description?: string;
  page?: DocsPageProps;
  props: ComponentProps<typeof OpenAPIPage>;
}) {
  return (
    <Docs
      tree={tree}
      pathname={pathname}
      params={params}
      page={{ full: true, ...page }}
    >
      {title && <h1 className="font-semibold text-3xl tracking-tight">{title}</h1>}
      {description && (
        <p className="text-base text-fd-muted-foreground mb-6 leading-relaxed">
          {description}
        </p>
      )}
      <div className="prose flex-1 max-w-none">
        <Suspense
          fallback={
            <div className="py-8 text-sm text-fd-muted-foreground">
              Loading API reference…
            </div>
          }
        >
          <OpenAPIPage {...props} />
        </Suspense>
      </div>
    </Docs>
  );
}
