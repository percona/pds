import { StrictMode } from "react";
import { createRoot, hydrateRoot } from "react-dom/client";
// First, so the layer order in index.css is set before the demo stylesheets declare theirs.
import "./index.css";
import { pageForPath } from "./lib/pages";
import { Root } from "./root";

const container = document.getElementById("root")!;
const app = (
  <StrictMode>
    <Root page={pageForPath(window.location.pathname)?.id} />
  </StrictMode>
);

// The build prerenders every page into its HTML; the dev server sends an empty root.
if (container.hasChildNodes()) {
  hydrateRoot(container, app);
} else {
  createRoot(container).render(app);
}
