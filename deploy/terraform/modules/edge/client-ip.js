// CloudFront Function (cloudfront-js-2.0), viewer request, on every
// dynamic request (ADR-019 slice 6): sets X-Notifex-Client-IP from the
// viewer's address, replacing any value or values the client sent, so the
// api can key per-IP limits on it (internal/clientip).
function handler(event) {
  var r = event.request;
  r.headers['x-notifex-client-ip'] = { value: event.viewer.ip };
  return r;
}
