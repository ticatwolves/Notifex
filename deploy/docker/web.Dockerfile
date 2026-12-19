# syntax=docker/dockerfile:1.7
# Notifex console (Next.js, ADR-003, ADR-017). Build context is web/.
# The base image is pinned by digest (multi-arch index); bump it deliberately
# and re-run the image scan.
ARG NODE_IMAGE=node:26-alpine@sha256:86e5f875d14818ce8131f24a3e8936c20694140045b8f03b645e60534852424e

FROM ${NODE_IMAGE} AS deps
WORKDIR /app
COPY package.json package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund

FROM ${NODE_IMAGE} AS build
WORKDIR /app
ENV NEXT_TELEMETRY_DISABLED=1
COPY --from=deps /app/node_modules ./node_modules
COPY . .
RUN npm run build

# Runtime: the standalone server only (no dev dependencies, no sources), as
# the unprivileged node user.
FROM ${NODE_IMAGE}
WORKDIR /app
ENV NODE_ENV=production NEXT_TELEMETRY_DISABLED=1 PORT=3000 HOSTNAME=0.0.0.0
# The server runs on node alone. Drop the package managers the base image
# bundles and busybox, so there is no shell or wget: unused here, and they
# carry CVEs of their own (Trivy, PR #10; CVE-2026-124747). busybox takes
# alpine-baselayout, which owns /tmp, with it; node puts /tmp back, as the
# shell's own tools are gone by then.
RUN rm -rf /usr/local/lib/node_modules/npm /usr/local/lib/node_modules/corepack \
      /usr/local/bin/npm /usr/local/bin/npx /usr/local/bin/corepack \
      /usr/local/bin/docker-entrypoint.sh \
    && apk del --no-cache alpine-baselayout busybox busybox-binsh ssl_client \
    && node -e "fs.mkdirSync('/tmp',{recursive:true});fs.chmodSync('/tmp',0o1777)"
COPY --from=build --chown=node:node /app/.next/standalone ./
COPY --from=build --chown=node:node /app/.next/static ./.next/static
USER node
EXPOSE 3000
# Exec form throughout: there is no shell to run a command line.
HEALTHCHECK --interval=10s --timeout=3s --retries=3 CMD ["node", "-e", "fetch('http://127.0.0.1:3000/healthz').then(r=>process.exit(r.ok?0:1),()=>process.exit(1))"]
ENTRYPOINT []
CMD ["node", "server.js"]
