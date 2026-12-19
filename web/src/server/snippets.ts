import "server-only";
import type { Channel, Content } from "./template";

// Ready-to-run trigger examples for one notification (ADR-017 amendment
// 2026-12-19). Plain HTTP, because the SDKs aren't published. Built on the
// server: the browser only receives the finished text. The API key is always
// read from the customer's environment, never written into an example.

export type Language = "curl" | "node" | "python" | "go";
export type Snippet = { id: Language; label: string; code: string };
type Json = null | boolean | number | string | Json[] | { [k: string]: Json };

// Shown when the console isn't configured with the API's public address.
export const API_PLACEHOLDER = "https://YOUR-NOTIFEX-API";

// recipient has the one address each enabled channel needs.
export function recipient(channels: Channel[]): Record<string, Json> {
  const r: Record<string, Json> = { id: "user_42" };
  for (const c of channels) {
    if (c === "email" || c === "outlook") r.email = "you@example.com";
    if (c === "sms") r.phone = "+919876543210";
    if (c === "whatsapp") r.whatsapp = "+919876543210";
    if (c === "push") r.push_tokens = ["DEVICE_TOKEN"];
    if (c === "slack") r.slack_user = "U012ABCDEF";
  }
  return r;
}

// payloadFrom collects the {{payload.…}} values a notification's messages
// use, so the example sends every value the message needs.
export function payloadFrom(messages: Content[]): Record<string, Json> {
  const out: Record<string, Json> = {};
  for (const [, tag] of JSON.stringify(messages).matchAll(/\{\{([^{}]*)\}\}/g)) {
    const m = tag!.trim().match(/^(#each\s+)?(?:#(?:if|unless|with)\s+)?payload\.([A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*)$/);
    if (!m) continue;
    const path = m[2]!.split(".");
    let node = out;
    for (const [i, part] of path.entries()) {
      if (part === "__proto__") break;
      const old = Object.hasOwn(node, part) ? node[part] : undefined;
      if (i === path.length - 1) {
        if (old === undefined) node[part] = m[1] ? ["example"] : "example";
      } else {
        const next = old && typeof old === "object" && !Array.isArray(old) ? old : {};
        node[part] = next;
        node = next;
      }
    }
  }
  return out;
}

const indent = (s: string, by: string) => s.replace(/\n/g, `\n${by}`);

// python writes a JSON value as a Python literal.
function python(v: Json, pad = ""): string {
  if (v === null) return "None";
  if (typeof v === "boolean") return v ? "True" : "False";
  if (typeof v !== "object") return JSON.stringify(v);
  const inner = `${pad}    `;
  if (Array.isArray(v)) return v.length ? `[${v.map((x) => python(x, pad)).join(", ")}]` : "[]";
  const rows = Object.entries(v).map(([k, x]) => `${inner}${JSON.stringify(k)}: ${python(x, inner)},`);
  return rows.length ? `{\n${rows.join("\n")}\n${pad}}` : "{}";
}

export function snippets(o: { url: string | null; workflow: string; channels: Channel[]; payload: Record<string, unknown> }): Snippet[] {
  const url = `${o.url ?? API_PLACEHOLDER}/v1/trigger`;
  const body = { workflow: o.workflow, recipients: [recipient(o.channels)], payload: o.payload as Record<string, Json> };
  const json = JSON.stringify(body, null, 2);
  return [
    { id: "curl", label: "curl", code: `curl -X POST ${url} \\
  -H "Authorization: Bearer $NOTIFEX_API_KEY" \\
  -H "Content-Type: application/json" \\
  -H "Idempotency-Key: $(uuidgen)" \\
  -d '${json.replaceAll("'", "'\\''")}'` },
    { id: "node", label: "Node.js", code: `const res = await fetch("${url}", {
  method: "POST",
  headers: {
    Authorization: \`Bearer \${process.env.NOTIFEX_API_KEY}\`,
    "Content-Type": "application/json",
    "Idempotency-Key": crypto.randomUUID(),
  },
  body: JSON.stringify(${indent(json, "  ")}),
});
console.log(res.status, await res.json());` },
    { id: "python", label: "Python", code: `import os, uuid
import requests  # pip install requests

res = requests.post(
    "${url}",
    headers={
        "Authorization": f"Bearer {os.environ['NOTIFEX_API_KEY']}",
        "Idempotency-Key": str(uuid.uuid4()),
    },
    json=${python(body, "    ")},
    timeout=10,
)
print(res.status_code, res.json())` },
    { id: "go", label: "Go", code: `package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
)

func main() {
	body := \`${json.replaceAll("`", "\\u0060")}\`
	req, err := http.NewRequest("POST", "${url}", strings.NewReader(body))
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("NOTIFEX_API_KEY"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", rand.Text())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Status, string(out))
}` },
  ];
}
