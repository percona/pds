import { useCallback } from "react";
import { usePageTheme } from "./page-theme";

export type Theme = "light" | "dark";

/** Shared with the console, so a visitor's choice carries across both. */
export const themeStorageKey = "pds-theme";

/**
 * The theme lives on the `dark` class of <html>, set before paint by the
 * inline script in index.html. This hook only reads and flips it. Reading goes
 * through the page theme store, so the prerendered HTML and the first client
 * render agree and the button switches icon once the real class is read.
 */
export function useTheme() {
  const theme = usePageTheme();

  const toggleTheme = useCallback(() => {
    const next: Theme = document.documentElement.classList.contains("dark") ? "light" : "dark";
    document.documentElement.classList.toggle("dark", next === "dark");
    try {
      localStorage.setItem(themeStorageKey, next);
    } catch {
      // Storage can be blocked; the toggle still works for this visit.
    }
  }, []);

  return { theme, toggleTheme };
}
