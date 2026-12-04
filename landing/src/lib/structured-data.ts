import { faqs } from "./faq";
import { canonicalUrl, type Page, siteOrigin } from "./pages";
import { githubUrl, productName } from "./site";

const organizationId = "https://www.percona.com/#organization";
const softwareId = `${siteOrigin}/#software`;

const organization = {
  "@type": "Organization",
  "@id": organizationId,
  name: "Percona",
  url: "https://www.percona.com",
  sameAs: ["https://github.com/percona"],
};

const software = {
  "@type": "SoftwareApplication",
  "@id": softwareId,
  name: productName,
  alternateName: "PDS",
  url: `${siteOrigin}/`,
  applicationCategory: "DeveloperApplication",
  operatingSystem: "Amazon EKS",
  description:
    "Creates an Amazon EKS cluster in your AWS account and runs MySQL, PostgreSQL and MongoDB there from one command. Open source, in alpha.",
  publisher: { "@id": organizationId },
  codeRepository: githubUrl,
  license: "https://www.apache.org/licenses/LICENSE-2.0",
  offers: { "@type": "Offer", name: "Yourself", price: "0", priceCurrency: "USD" },
};

/** The JSON-LD graph for a page: who publishes PDS, what it is, and the page itself. */
export function structuredData(page: Page): Record<string, unknown> {
  const pageNode =
    page.id === "home"
      ? {
          "@type": "FAQPage",
          "@id": `${canonicalUrl(page)}#faq`,
          mainEntity: faqs.map(({ q, a }) => ({
            "@type": "Question",
            name: q,
            acceptedAnswer: { "@type": "Answer", text: a },
          })),
        }
      : {
          "@type": "WebPage",
          "@id": canonicalUrl(page),
          url: canonicalUrl(page),
          name: page.title,
          description: page.description,
          about: { "@id": softwareId },
          publisher: { "@id": organizationId },
        };

  return { "@context": "https://schema.org", "@graph": [organization, software, pageNode] };
}
