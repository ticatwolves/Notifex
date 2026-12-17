-- Pipeline report for a load run (make load-pipeline, load-drain,
-- drill-failover): psql -v slug=... -v since=...
-- Outbox publish lag, dispatch lag and throughput for notifications
-- accepted since :since. Read-only; correctness is k6/verify.sql.
\set ON_ERROR_STOP on
\pset footer off

\echo '== accepted'
SELECT count(DISTINCT n.run_id) AS runs, count(*) AS notifications,
       min(n.created_at) AS first_accept, max(n.created_at) AS last_accept
FROM notifications n JOIN tenants t ON t.id = n.tenant_id
WHERE t.slug = :'slug' AND n.created_at >= :'since'::timestamptz;

\echo '== outbox: accept -> published to SQS, seconds (fast path is ~0; the relay polls)'
SELECT count(*) AS rows,
       count(*) FILTER (WHERE o.published_at IS NULL) AS unpublished,
       round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM o.published_at - o.created_at))::numeric, 3) AS p50,
       round(percentile_cont(0.99) WITHIN GROUP (ORDER BY extract(epoch FROM o.published_at - o.created_at))::numeric, 3) AS p99,
       round(max(extract(epoch FROM o.published_at - o.created_at))::numeric, 3) AS max,
       count(*) FILTER (WHERE o.published_at - o.created_at > interval '1 second') AS over_1s
FROM dispatch_outbox o JOIN tenants t ON t.id = o.tenant_id
WHERE t.slug = :'slug' AND o.created_at >= :'since'::timestamptz;

\echo '== dispatch: sends per second (the dispatcher outcome event per notification)'
WITH sent AS (
  SELECT e.created_at AS at
  FROM notification_events e JOIN tenants t ON t.id = e.tenant_id
  JOIN notifications n ON n.tenant_id = e.tenant_id AND n.id = e.notification_id
  WHERE t.slug = :'slug' AND n.created_at >= :'since'::timestamptz
    AND e.type IN ('sent', 'delivered') AND e.detail->>'source' IS DISTINCT FROM 'receipt'
), per_sec AS (
  SELECT date_trunc('second', at) AS s, count(*) AS c FROM sent GROUP BY 1
)
SELECT (SELECT count(*) FROM sent) AS sends,
       round(((SELECT count(*) FROM sent) / greatest(extract(epoch FROM (SELECT max(at) - min(at) FROM sent)), 1))::numeric, 1) AS avg_per_s,
       (SELECT max(c) FROM per_sec) AS peak_1s,
       (SELECT round(max(w)::numeric / 5, 1) FROM (
          SELECT sum(c) OVER (ORDER BY s RANGE BETWEEN interval '4 seconds' PRECEDING AND CURRENT ROW) AS w FROM per_sec) x) AS peak_5s_avg,
       round(extract(epoch FROM (SELECT max(at) - min(at) FROM sent))::numeric, 1) AS span_s;

\echo '== dispatch lag (accept -> dispatcher outcome), seconds'
SELECT n.channel, count(*) AS n,
       round(percentile_cont(0.50) WITHIN GROUP (ORDER BY extract(epoch FROM e.created_at - n.created_at))::numeric, 3) AS p50,
       round(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM e.created_at - n.created_at))::numeric, 3) AS p95,
       round(percentile_cont(0.99) WITHIN GROUP (ORDER BY extract(epoch FROM e.created_at - n.created_at))::numeric, 3) AS p99,
       round(max(extract(epoch FROM e.created_at - n.created_at))::numeric, 3) AS max
FROM notifications n
JOIN tenants t ON t.id = n.tenant_id
JOIN notification_events e ON e.tenant_id = n.tenant_id AND e.notification_id = n.id AND e.type IN ('sent', 'delivered')
  AND e.detail->>'source' IS DISTINCT FROM 'receipt'
WHERE t.slug = :'slug' AND n.created_at >= :'since'::timestamptz
GROUP BY 1 ORDER BY 1;

\echo '== attempts (a reclaim after a crash or redelivery shows as attempt > 1)'
SELECT n.attempt, count(*) FROM notifications n JOIN tenants t ON t.id = n.tenant_id
WHERE t.slug = :'slug' AND n.created_at >= :'since'::timestamptz GROUP BY 1 ORDER BY 1;
