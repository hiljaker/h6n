# ADR 0005: Frontend embedding (Next.js static export in the Go binary)

- **Status:** Accepted; implemented in `web/`, `internal/webui/webui.go`, `internal/api/server.go`, `Dockerfile`
- **Date:** 2026-12-25
- **Deciders:** h6n maintainers
- **Related:** [ADR 0001](0001-stack-and-licensing.md), [srs.md](../srs.md) UX-, SEC-09, [threat-model.md](../threat-model.md)

## Context

h6n ships a dashboard for schedules, escalation policies, services, channels, incidents, postmortems, members, tokens, and config, plus an acknowledge page for phones. The operator installs one binary and one database. A Node.js runtime in production would double the runtime surface and break the single-binary model.

The web source lives in `web/`: Next.js 16.5.3 static export, React 19.3.1, strict TypeScript 5.9.3, TanStack Query 5.108.9, ESLint 10, and pnpm, with plain CSS and inline SVG icons. It uses no external fonts or CDNs and no form, schema, or UI component libraries (no Zod, React Hook Form, MUI, or Tailwind). The acknowledge page is deliberately separate: it is rendered by Go, not by Next.js.

## Decision

### Build and embedding pipeline

1. `web/` is a Next.js 16 App Router project with `output: 'export'`, `trailingSlash: true`, `images: { unoptimized: true }`, and `reactStrictMode: true` (`web/next.config.ts`). It uses one client-rendered route `/`.
2. `pnpm --dir web install --frozen-lockfile && pnpm --dir web build` emits static assets to `web/out/`.
3. The build copies `web/out/.` into `internal/webui/dist/` and keeps `internal/webui/dist/.gitkeep`. **Only `.gitkeep` is committed**; `.gitignore` ignores the rest of `dist/`.
4. `internal/webui/webui.go` embeds `//go:embed all:dist` and serves files with `http.ServeContent`.
5. `make web-build` performs steps 2 and 3; `make build` builds `bin/h6n`; `make build-full` does both. The Dockerfile builds the web export in a `node:24-alpine` stage and copies it into the Go build stage, producing a distroless image whose `CMD` is `["serve"]`.
6. Without a web build, the embedded `dist` contains only `.gitkeep`. The API and ack page work, but non-API `GET` routes (including `/`) return `404` with the body `dashboard not built`. CI's `web` job and the release workflow both run the web build; a bare `go build` does not.

### Routing rules

Routes are matched in this order (`internal/api/server.go`):

1. **Operational endpoints:** `GET /healthz`, `/readyz`, `/metrics`.
2. **Public ack page (HTML):** `GET /ack/:token`, `POST /ack/:token` (Go `html/template`).
3. **Ingest:** `POST /v2/enqueue`, `POST /integrations/alertmanager/:key`, `POST /integrations/uptime-kuma/:key`.
4. **API:** `/api/v1/...` including `GET`/`POST /api/v1/ack/:token`.
5. **Fallback (`NoRoute`):** if the path starts with `/api/` or `/integrations/` or `/v2/`, or the method is not `GET`, respond with JSON `404 NOT_FOUND`. Otherwise call `webui.Serve`:
   - `/` maps to `index.html`;
   - if the cleaned path names a file in `dist`, serve it;
   - otherwise fall back to `index.html` (the app has no client router, so any unknown GET path simply renders the app), or `404 "dashboard not built"` when `index.html` is absent.

### Caching and headers

- `internal/webui.Serve` sets `Content-Type` by extension and `Cache-Control: no-cache` for HTML; files under `_next/static/` get `Cache-Control: public, max-age=31536000, immutable`.
- Every response passes through the security header middleware:
  - `X-Content-Type-Options: nosniff`
  - `X-Frame-Options: DENY`
  - `Referrer-Policy: no-referrer`
  - `Permissions-Policy: camera=(), microphone=(), geolocation=()`
  - `Content-Security-Policy: default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`
  - `Strict-Transport-Security: max-age=31536000; includeSubDomains` when `H6N_BASE_URL` starts with `https://`
- `'unsafe-inline'` in `script-src` and `style-src` is required by the Next.js static export bootstrap (inline hydration scripts and styles). The policy still blocks third-party origins; the dashboard loads no external scripts, fonts, images, or analytics. Because `unsafe-inline` weakens CSP as an XSS defense, XSS protection rests primarily on React escaping and on never injecting raw HTML (no `dangerouslySetInnerHTML` in `web/`).
- Server-rendered HTML (the ack page) goes through `html/template` auto-escaping and does not need inline scripts.

### The two frontends

**Dashboard (`web/`).** One client-rendered route `/` with React-state tab navigation (no hash history or deep links): Overview, Incidents, On-call, Escalation, Services, Channels, Settings. Forms are React controlled components with plain CSS and inline SVG icons. It talks to relative `/api/v1/...` URLs with the HttpOnly session cookie; it never stores tokens in web storage. `401` responses redirect to the sign-in screen. Role checks hide or disable controls (`canManage`, `canRespond`) for usability only; the API enforces access. There is no polling or auto-refresh; data changes on user action or after mutations. The incident list is a single page of up to 100 items (the API allows up to 200). There are no per-incident URLs or deep links in v0.1.

**Acknowledge page (`internal/api/public.go`).** `GET /ack/{token}` renders a self-contained HTML page with inline CSS and no JavaScript: viewport meta, `noindex, nofollow`, workspace name, summary, severity, status, service, and timestamps. When the token is valid and the incident is not resolved it shows a form posting to `POST /ack/{token}` with `action=ack` (only for `open` incidents) or `action=resolve`; buttons are at least 52px tall and the layout is mobile-first. On success the handler redirects `303` to `/ack/{token}?done=1`. Unknown tokens render a `404` "Link not found" page; expired or revoked tokens render `410` with an explanatory notice; resolved incidents show that no action is needed. The page calls no other origin and requires no session.

### Development workflow

- `pnpm --dir web dev` runs the Next.js dev server with its own port. `web/next.config.ts` defines no API proxy, so relative `/api/v1` calls need a same-origin proxy or the embedded build. The supported local loop is `make web-build && make run` (Go serves the built export and the API on `:8080`), or `pnpm dev` behind a local reverse proxy that forwards `/api` to `:8080`.
- `H6N_BASE_URL` is server-side and used for ack links and Origin checks; no API base URL is compiled into the frontend.

### Constraints accepted from static export

- No SSR, server actions, route handlers, middleware, ISR, or runtime image optimization in `web/`.
- Authentication and role gating in the browser are conveniences; the Go API is the security boundary.
- The static export cannot set per-route headers; Go sets headers for all responses.
- The built dashboard adds its asset size to the binary; a binary built without web assets serves no dashboard.

## Consequences

### Positive

- One artifact to ship, version, and run; no Node.js in production.
- No CORS, no separate web origin, no cross-site cookies for the dashboard.
- Works without outbound internet access; no third-party assets.
- The ack page is tiny, server-rendered, and works even if the dashboard bundle is not built.

### Negative and risks

- `script-src 'unsafe-inline'` weakens CSP; XSS prevention depends on React escaping and code review (UX-04).
- Without `make web-build` (or the Docker/CI web stage) the binary has no dashboard; only `.gitkeep` is committed.
- A web change requires rebuilding the binary.
- The dashboard is a single route with no deep links or hash history; an incident cannot be linked directly. It does not poll or auto-refresh, and the incident list is a single page of up to 100 items.
- No committed Playwright/axe suite or CI browser job exists (H6N-26). The frontend was verified with a temporary Playwright harness against a mock API (kept outside the repository, not committed): all CRUD flows, owner/responder/viewer role checks, and a 360px mobile layout passed, and axe-core (WCAG 2.0/2.1/2.2 A + AA) reported 0 violations across login, all views, incident drawer, dialogs, and settings. A manual browser smoke test passed on 2026-12-25. Because the harness is not committed and ran against a mock API, the committed suite and CI gate remain pending.

## Alternatives considered

| Alternative | Why not chosen |
| --- | --- |
| Server-rendered Go templates for the whole UI | More template code for a rich dashboard; the ack page is the one place where Go templates are used. |
| Next.js server mode in a second container | Adds a Node.js runtime and another process to operate. |
| Separate static hosting or CDN | Breaks the single-binary install and introduces CORS and cross-site cookies. |
| Hash- or nonce-based CSP with static export | Inline bootstrap scripts emitted by Next's export make nonce/hash delivery impractical without a custom post-build pipeline; not done in v0.1. |
| Embedding the Next.js standalone server | Still requires Node.js. |
