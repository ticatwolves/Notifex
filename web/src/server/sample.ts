import "server-only";

// samplePayload builds a starting sample for the preview from a payload
// schema's top-level properties (strings, numbers, booleans, nested objects).
export function samplePayload(schema: unknown): string {
  const build = (s: unknown, depth: number): unknown => {
    if (!s || typeof s !== "object" || depth > 3) return "example";
    const node = s as { type?: unknown; properties?: Record<string, unknown>; items?: unknown; examples?: unknown[] };
    if (Array.isArray(node.examples) && node.examples.length) return node.examples[0];
    switch (node.type) {
      case "object": return Object.fromEntries(Object.entries(node.properties ?? {}).map(([k, v]) => [k, build(v, depth + 1)]));
      case "array": return [build(node.items, depth + 1)];
      case "integer": case "number": return 1;
      case "boolean": return true;
      default: return node.properties ? build({ ...node, type: "object" }, depth) : "example";
    }
  };
  const v = schema ? build(schema, 0) : {};
  return JSON.stringify(v && typeof v === "object" && !Array.isArray(v) ? v : {}, null, 2);
}
