/** A web address a click may follow: https only, so a link from a third party cannot run script. */
export function safeLink(url: string | undefined): string | undefined {
  try {
    return url && new URL(url).protocol === "https:" ? url : undefined;
  } catch {
    return undefined;
  }
}
