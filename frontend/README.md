# TripMate Frontend (Next.js)

Next.js (App Router) + React 19 + TypeScript (Strict) web application with Tailwind CSS, shadcn/ui, MapLibre GL JS (OpenFreeMap vector tiles), Better Auth, scannable UPI QR settlements (`qrcode.react`), and direct SSE sync to the Go backend.

## Planned Layout

```text
frontend/
├── app/                  # App Router pages & Better Auth (/api/auth/[...all])
├── components/           # MapLibre map, Timeline, Lock/Cancel modals, Diff UI, Splits, UPI QR, Chaos Simulator
└── lib/                  # Better Auth server/client, API client, direct SSE client, shared TypeScript types
```

## Authentication (Better Auth + Google OAuth 2.0)

Auth is handled by Better Auth (`lib/auth.ts`, `lib/auth-client.ts`, `app/api/auth/[...all]/route.ts`) backed by Neon Postgres and issuing EdDSA (Ed25519) JWTs at `/api/auth/jwks` for the Go backend.

Required packages in `frontend/package.json`:
- `better-auth`
- `pg` (and `@types/pg` as devDependency)

Google Cloud OAuth 2.0 Web Client callback URLs:
- Local development: `http://localhost:3000/api/auth/callback/google`
- Production (Vercel): `https://<your-vercel-domain>/api/auth/callback/google`

After setting `DATABASE_URL` and `BETTER_AUTH_SECRET` in `frontend/.env.local`, initialize Better Auth's Postgres tables with:

```bash
npx @better-auth/cli migrate
```

## Local Checks (Once Scaffolded in Phase 1)

```bash
npm run lint
npx tsc --noEmit
npm run build
```
