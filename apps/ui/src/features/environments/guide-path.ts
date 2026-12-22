/**
 * Where a command guide for an environment lives. The namespace rides in the query
 * because a guide is read around a disconnect, when the environments list no
 * longer knows it, and so does whether the environment was local, for a guide
 * that reads differently then.
 */
export function guidePath(
  environment: string,
  guide: string,
  namespace?: string,
  local = false,
): string {
  const path = `/environments/${encodeURIComponent(environment)}/${guide}`;
  const query = new URLSearchParams();
  if (namespace) query.set("namespace", namespace);
  if (local) query.set("local", "true");

  return query.size > 0 ? `${path}?${query.toString()}` : path;
}
