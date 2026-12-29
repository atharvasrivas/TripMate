# Contributing to TripMate

One issue, one branch, one pull request.

## Team Roles & Ownership

| Member | GitHub | Role | Primary Ownership |
| --- | --- | --- | --- |
| **Atharva Srivastava** | `@atharvasrivas` | Technical Lead | AI/Automation (`backend/internal/agent/`, `rescue/`, `sentinel/`), Backend Architecture & Integration (`cmd/server/`, `auth/`, `providers/`, `realtime/`, `db/migrations/`), and Final Reviewer/Approver for all PRs |
| **Arya Verma** | `@aryaverma3048-web` | Backend & Delivery | Backend features (`backend/internal/trips/`, `splits/`, `db/queries/`, invite codes, undo snapshots), Deployment/DevOps (Render & Vercel), and Pitch |
| **Tarushi Malhotra** | `@tarushimalhotra1403` | Frontend & Design | Frontend development (`frontend/`) and UI/UX (MapLibre GL, Timeline, Diff UI, Splits & UPI QR, Chaos Simulator) |

Stay in your primary area where possible. If your task requires a change in another area or to a shared database schema / API contract, coordinate in the issue before opening the PR.

---

## Development Workflow

1. **Pick an assigned issue** from the TripMate GitHub Project Board and move it to **In Progress**.
   - Check the **Needs first** field in the issue. If a dependency isn't merged yet, comment in the issue instead of guessing.
2. **Create a fresh branch from `main`:**
   ```bash
   git switch main && git pull
   git switch -c feat/12-invite-code-join
   ```
   **Branch naming conventions:**
   - `feat/<issue>-<short-topic>` — new features
   - `fix/<issue>-<short-topic>` — bug fixes
   - `ui/<issue>-<short-topic>` — frontend layout, styling, or UX work
   - `docs/<short-topic>` — documentation updates
   - `chore/<short-topic>` — tooling, CI, or config changes
3. **Commit small, working pieces** using Conventional Commits:
   - Format: `<type>(<scope>): <clear description>`
   - Types: `feat`, `fix`, `docs`, `test`, `refactor`, `chore`
   - Scopes: `backend`, `frontend`, `auth`, `rescue`, `sentinel`, `splits`, `infra`, `repo`
   - Example: `feat(splits): implement minimum-transfer settlement algorithm`
4. **Run local checks before pushing:**
   - Backend (`backend/`): `go fmt ./...`, `go vet ./...`, `go test ./...`
   - Frontend (`frontend/`): `npm run lint`, `npx tsc --noEmit`, `npm run build`
5. **Open a Pull Request against `main`:**
   - Use the same Conventional Commit style for the PR title.
   - Fill out the entire PR template and include `Closes #<issue-number>` so merging automatically closes the issue.
   - Move the issue to **In Review** on the Project Board.
6. **Review & Iteration:**
   - Every PR automatically requests review from `@atharvasrivas` (via `.github/CODEOWNERS`).
   - Direct pushes to `main` are blocked, and only `@atharvasrivas` approves and merges into `main`.
   - If **Changes Requested**, move the card to **Changes Requested**, push fixes to the **same branch**, resolve the review conversations, and re-request review. (Pushing new commits automatically dismisses prior approvals.)
   - Once approved and CI checks pass, the PR is merged via **Squash and Merge** to keep `main` history clean.

Stuck for more than an hour? Comment in the issue with what you tried and tag the teammate who owns the related area.

---

## Ground Rules

- **No secrets in the repo.** Keep all keys in `backend/.env` or `frontend/.env.local` (both are gitignored). If you add a new environment variable, document its key name in the matching `.env.example`.
- **Protect shared contracts.** Do not alter database tables, shared TypeScript types, or Go JSON response shapes without updating the matching docs/tests and notifying the team.
- **Say what you didn't test.** Every PR must state exact verification steps run and honestly list anything not tested.
- **Respect core invariants.** Never weaken locked-stop validation, integer-paise math, or external venue ID verification.
