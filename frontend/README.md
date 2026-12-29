# TripMate Frontend (Next.js)

Next.js (App Router) + React 19 + TypeScript (Strict) web application with Tailwind CSS, shadcn/ui, MapLibre GL JS (OpenFreeMap vector tiles), Better Auth, scannable UPI QR settlements (`qrcode.react`), and direct SSE sync to the Go backend.

## Planned Layout

```text
frontend/
├── app/                  # App Router pages & Better Auth (/api/auth/[...all])
├── components/           # MapLibre map, Timeline, Lock/Cancel modals, Diff UI, Splits, UPI QR, Chaos Simulator
└── lib/                  # Better Auth client, API client, direct SSE client, shared TypeScript types
```

## Local Checks (Once Scaffolded in Phase 1)

```bash
npm run lint
npx tsc --noEmit
npm run build
```
