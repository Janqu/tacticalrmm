// Filtering for searchable selects. Kept out of the component so the matching
// rules stay testable, and deliberately simple: a case- and accent-insensitive
// substring match on the visible label, which is what an operator types when
// hunting for a timezone, a host or a storage target.

function normalize(value) {
  return String(value ?? "")
    .normalize("NFD")
    .replace(/[̀-ͯ]/g, "")
    .toLocaleLowerCase();
}

export function matchOption(label, query) {
  const wanted = normalize(query).trim();
  if (!wanted) return true;
  const haystack = normalize(label);
  // Every whitespace-separated term has to appear, so "berlin eu" finds
  // "Europe/Berlin" whatever order they were typed in.
  return wanted.split(/\s+/).every((term) => haystack.includes(term));
}

export function filterOptions(entries = [], query = "") {
  if (!String(query ?? "").trim()) return entries;
  return entries.filter((entry) => matchOption(entry?.label, query));
}
