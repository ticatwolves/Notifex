// Container and load-balancer health: the process is up. It never calls the
// API (a dependency outage must not take the console's tasks out of service).
export function GET() {
  return Response.json({ status: "ok" }, { headers: { "Cache-Control": "no-store" } });
}
