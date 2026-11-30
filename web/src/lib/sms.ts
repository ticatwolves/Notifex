// SMS encoding and segmentation (3GPP TS 23.038), a port of the API's
// render.SMSSegments (internal/workflow/render/sms.go) for the live counter
// in the template editor. The preview's count (from the API, on rendered
// text) is authoritative; this one counts the template text as typed.

export type SMSInfo = { encoding: "gsm7" | "ucs2"; segments: number; units: number; ucs2: string[] };

// GSM 03.38 default alphabet (one septet each) and extension table (two).
const BASIC = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà";
const EXT = "^{}\\[~]|€\f";
const width = new Map<string, number>([...[...BASIC].map((c) => [c, 1] as const), ...[...EXT].map((c) => [c, 2] as const)]);

// Multipart segments never split an escape sequence or a surrogate pair.
export function smsSegments(s: string): SMSInfo {
  const chars = [...s]; // code points
  let encoding: SMSInfo["encoding"] = "gsm7";
  const ucs2: string[] = [];
  for (const c of chars) {
    if (!width.has(c)) {
      encoding = "ucs2";
      if (!ucs2.includes(c) && ucs2.length < 20) ucs2.push(c);
    }
  }
  const [single, multi] = encoding === "gsm7" ? [160, 153] : [70, 67];
  const widths = chars.map((c) => (encoding === "gsm7" ? width.get(c)! : c.length)); // UTF-16 units
  const units = widths.reduce((a, b) => a + b, 0);
  let segments = 0;
  if (units > 0 && units <= single) segments = 1;
  else if (units > single) {
    segments = 1;
    let used = 0;
    for (const w of widths) {
      if (used + w > multi) {
        segments++;
        used = 0;
      }
      used += w;
    }
  }
  return { encoding, segments, units, ucs2: encoding === "ucs2" ? ucs2 : [] };
}
