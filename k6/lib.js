// Shared helpers. No remote imports: k6 scripts never fetch code at run time.

// Recipients. Locally the dispatcher records sends with mock vendors, so any
// address will do. Anywhere else (staging) vendors are live, so a load test
// sends real email and SMS: the scripts refuse to start until EMAIL_TO is set
// (use SES's mailbox simulator, success@simulator.amazonses.com, which
// doesn't touch the account's bounce or complaint rates), and they send
// no phone number unless PHONE_TO is set (docs/runbooks/phase-8b.md).
const BASE = __ENV.BASE_URL || 'http://localhost:8080';
// Local means plain http to this machine or a compose service (a host with
// no dot, such as api); staging is only reachable over https.
export const LOCAL = /^http:\/\/(localhost|127\.0\.0\.1|\[::1\]|[^/:.]+|[^/:]+\.localhost|host\.docker\.internal)(:\d+)?(\/|$)/.test(BASE);
if (!LOCAL) {
  if (!/^[^@\s]+@[^@\s]+$/.test(__ENV.EMAIL_TO || '')) {
    throw new Error(`BASE_URL ${BASE} is not local and vendors there are live: set EMAIL_TO (success@simulator.amazonses.com)`);
  }
  if (__ENV.PHONE_TO && !/^\+[1-9]\d{6,14}$/.test(__ENV.PHONE_TO)) {
    throw new Error('PHONE_TO must be an E.164 number');
  }
}

// recipient is one recipient for a trigger: localEmail and a fixed test
// number locally; EMAIL_TO (and PHONE_TO only if set) elsewhere.
export function recipient(id, localEmail) {
  if (LOCAL) return { id, email: localEmail, phone: '+919876543210' };
  const r = { id, email: __ENV.EMAIL_TO };
  if (__ENV.PHONE_TO) r.phone = __ENV.PHONE_TO;
  return r;
}

// uuid4 is an RFC 4122 v4 id for Idempotency-Key (uniqueness, not secrecy).
export function uuid4() {
  const b = new Uint8Array(16);
  crypto.getRandomValues(b);
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}
