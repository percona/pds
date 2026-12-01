// Builds the landing page and prerenders every page into its own HTML file, so
// crawlers that run no JavaScript read the same text a visitor sees.
//
//   node scripts/build.mjs [--outDir DIR]
//
// It writes DIR/index.html, DIR/<page>/index.html for every other page,
// DIR/404.html and DIR/sitemap.xml. DIR defaults to dist and is emptied first.
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { build } from "vite";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const args = process.argv.slice(2);
const outIndex = args.indexOf("--outDir");
const outDir = resolve(outIndex >= 0 ? args[outIndex + 1] : join(root, "dist"));
const ssrDir = join(root, "node_modules", ".tmp", "prerender");

await build({ root, build: { outDir, emptyOutDir: true } });
await build({
  root,
  logLevel: "warn",
  build: { ssr: "src/entry-server.tsx", outDir: ssrDir, emptyOutDir: true },
});

const server = await import(pathToFileURL(join(ssrDir, "entry-server.js")).href);
const template = await readFile(join(outDir, "index.html"), "utf8");

await Promise.all(
  server.pages.map(async (page) => {
    const file = join(outDir, page.path, "index.html");
    await mkdir(dirname(file), { recursive: true });
    await writeFile(file, server.applyPage(template, page, server.renderPage(page)));
  }),
);

await writeFile(
  join(outDir, "404.html"),
  server.applyHead(template, server.notFoundHead(), server.renderNotFound()),
);

// SOURCE_DATE_EPOCH keeps a rebuild of the same commit byte for byte the same.
const built = process.env.SOURCE_DATE_EPOCH
  ? new Date(Number(process.env.SOURCE_DATE_EPOCH) * 1000)
  : new Date();
await writeFile(
  join(outDir, "sitemap.xml"),
  server.sitemapXml(server.pages, built.toISOString().slice(0, 10)),
);

await rm(ssrDir, { recursive: true, force: true });
