/** Up to two letters for a person's avatar: the first of each of their first two words. */
export function initials(name: string): string {
  return name
    .split(/\s+/)
    .filter((word) => word !== "")
    .map((word) => word[0])
    .join("")
    .slice(0, 2)
    .toUpperCase();
}
