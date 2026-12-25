import { source } from '@/lib/source';
import { DocsBody, DocsDescription, DocsPage, DocsTitle } from 'fumadocs-ui/layouts/docs/page';
import { notFound } from 'next/navigation';
import { getMDXComponents } from '@/components/mdx';
import type { Metadata } from 'next';
import { createRelativeLink } from 'fumadocs-ui/mdx';
import { GraphQLPage, OpenAPIPage } from '@/components/api-page';

export default async function Page(props: { params: Promise<{ slug?: string[] }> }) {
    const params = await props.params;
    const page = source.getPage(params.slug);
    if (!page) notFound();

    // for OpenAPI pages
    if (page.type === 'api' || page.type === 'conduit') {
        return (
            <DocsPage full>
                <h1 className="text-[1.75em] font-semibold">{page.data.title}</h1>
                <DocsBody>
                    <OpenAPIPage {...page.data.getOpenAPIPageProps()} />
                </DocsBody>
            </DocsPage>
        );
    }

    // for GraphQL pages
    else if (page.type === 'graphql') {
        return (
            <DocsPage toc={page.data.toc} full>
                <DocsTitle>{page.data.title}</DocsTitle>
                <DocsDescription>{page.data.description}</DocsDescription>
                <DocsBody>
                    <GraphQLPage {...page.data.getGraphQLPageProps()} />
                </DocsBody>
            </DocsPage>
        );
    }

    const MDX = page.data.body;

    return (
        <DocsPage
            toc={page.data.toc}
            full={page.data.full}
            tableOfContent={{ style: 'clerk' }}
            tableOfContentPopover={{ style: 'clerk' }}
        >
            <DocsTitle>{page.data.title}</DocsTitle>
            <DocsDescription>{page.data.description}</DocsDescription>
            <DocsBody>
                <MDX
                    components={getMDXComponents({
                        // this allows you to link to other pages with relative file paths
                        a: createRelativeLink(source, page),
                    })}
                />
            </DocsBody>
        </DocsPage>
    );
}

export async function generateStaticParams() {
    return source.generateParams();
}

export async function generateMetadata(props: { params: Promise<{ slug?: string[] }> }): Promise<Metadata> {
    const params = await props.params;
    const page = source.getPage(params.slug);
    if (!page) notFound();

    return {
        title: page.data.title,
        metadataBase: new URL('https://docs.platrium.org'),
        description: page.data.description,
        alternates: {
            canonical: page.url
        }
    };
}
