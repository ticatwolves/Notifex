import { describe, expect, it } from "vitest";
import { smsSegments } from "./sms";

// The same cases as the API's TestSMSSegments (internal/workflow/render).
const r = (s: string, n: number) => s.repeat(n);
describe("smsSegments matches the API's counter", () => {
  it.each([
    ["empty", "", "gsm7", 0, 0],
    ["160 gsm", r("a", 160), "gsm7", 160, 1],
    ["161 gsm", r("a", 161), "gsm7", 161, 2],
    ["306 gsm", r("a", 306), "gsm7", 306, 2],
    ["307 gsm", r("a", 307), "gsm7", 307, 3],
    ["extension chars count 2", r("€", 80), "gsm7", 160, 1],
    ["escape pair fits one segment", r("a", 158) + "€", "gsm7", 160, 1],
    ["escape pair pushed to next segment", r("a", 152) + "€" + r("a", 152), "gsm7", 306, 3],
    ["70 ucs2", r("न", 70), "ucs2", 70, 1],
    ["71 ucs2", r("न", 71), "ucs2", 71, 2],
    ["emoji is two units", "😀", "ucs2", 2, 1],
    ["surrogate pair pushed to next segment", r("न", 66) + "😀" + r("न", 66), "ucs2", 134, 3],
    ["newlines are gsm", "a\nb\rc", "gsm7", 5, 1],
  ])("%s", (_name, s, enc, units, segments) => {
    const info = smsSegments(s);
    expect([info.encoding, info.units, info.segments]).toEqual([enc, units, segments]);
  });
  it("lists the characters that forced UCS-2", () => {
    expect(smsSegments("Hello ₹500 नमस्ते").ucs2).toEqual(["₹", "न", "म", "स", "्", "त", "े"]);
  });
});
