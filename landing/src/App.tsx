import { PageLayout } from "@/components/page-layout";
import { Faq } from "@/sections/faq";
import { Hero } from "@/sections/hero";
import { Operations } from "@/sections/operations";
import { Proof } from "@/sections/proof";
import { Pricing } from "@/sections/pricing";

export function App() {
  return (
    <PageLayout>
      <Hero />
      <Proof />
      <Operations />
      <Pricing />
      <Faq />
    </PageLayout>
  );
}
