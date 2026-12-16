// Failover drill load (docs/07 "Failover"; ADR-008, ADR-019 slice 8): a
// steady trigger rate while the drill script breaks things (make
// drill-failover locally; in 8b, a forced RDS failover and stopped tasks).
//
// Each trigger behaves like the SDKs: on a network error, 429 or 5xx it
// retries with the SAME Idempotency-Key, backing off up to RETRY_FOR
// seconds. Pass criteria are checked here (no trigger given up on) and in
// the database afterwards (k6/verify.sql: nothing lost, nothing billed
// twice).
import http from 'k6/http';
import { check, sleep } from 'k6';
import { Counter, Trend } from 'k6/metrics';
import { uuid4 } from './lib.js';

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const KEYS = (__ENV.API_KEYS || 'test_key').split(',');
const RATE = parseInt(__ENV.RATE || '20');
const RETRY_FOR = parseFloat(__ENV.RETRY_FOR || '180');

const retried = new Counter('trigger_retried');
const gaveUp = new Counter('trigger_gave_up');
const accepted = new Counter('trigger_accepted'); // compared with runs in the database: a retry must not make a second run
const eventual = new Trend('trigger_eventual_ms', true); // first attempt -> accepted, retries included

export const options = {
  scenarios: {
    steady: { executor: 'constant-arrival-rate', rate: RATE, timeUnit: '1s', duration: __ENV.DURATION || '5m',
              preAllocatedVUs: 50, maxVUs: Math.max(200, RATE * 20) },
  },
  thresholds: {
    trigger_gave_up: ['count<1'],     // every trigger was eventually accepted
    checks: ['rate==1'],
    dropped_iterations: ['count<1'],
  },
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
};

function retryable(r) {
  return r.status === 0 || r.status === 429 || r.status >= 500;
}

export default function () {
  const key = KEYS[Math.floor(Math.random() * KEYS.length)];
  const idem = uuid4();
  const body = JSON.stringify({
    workflow: __ENV.WORKFLOW || 'order_shipped',
    recipients: [{ id: `r${__VU}-${__ITER}`, email: `user${__VU}@example.test`, phone: '+919876543210' }],
    payload: { order_id: `F${__VU}-${__ITER}`, tracking_url: 'https://example.test/t/1' },
  });
  const params = { headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${key}`, 'Idempotency-Key': idem }, timeout: '10s' };
  const start = Date.now();
  let backoff = 0.25;
  for (let attempt = 1; ; attempt++) {
    const r = http.post(`${BASE}/v1/trigger`, body, params);
    if (!retryable(r)) {
      if (attempt > 1) retried.add(1);
      check(r, { 'accepted (202) eventually': (x) => x.status === 202 });
      if (r.status === 202) {
        accepted.add(1);
        eventual.add(Date.now() - start);
      }
      return;
    }
    if ((Date.now() - start) / 1000 > RETRY_FOR) {
      gaveUp.add(1);
      return;
    }
    const ra = parseFloat(r.headers['Retry-After'] || '0');
    sleep(Math.max(ra, backoff) * (0.5 + Math.random()));
    backoff = Math.min(backoff * 2, 8);
  }
}
