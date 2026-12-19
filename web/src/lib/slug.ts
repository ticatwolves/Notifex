// slug turns a name into an API key part: lowercase letters, digits and a
// separator. Names with none of those (other scripts, emoji) use fallback.
export function slug(name: string, sep: "-" | "_", fallback: string): string {
  const s = name.normalize("NFKD").replace(/[\u0300-\u036f]/g, "").toLowerCase().replace(/[^a-z0-9]+/g, sep).slice(0, 63);
  return s.replace(/^[-_]+|[-_]+$/g, "") || fallback;
}
