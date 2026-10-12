# Implementation Plan — ccw

> **Execution rule: VERTICAL SLICES, RUN IN WAVES.** `/ccf:cook` runs tasks with no link between them (no `Depends on`, no shared file, no shared hotspot) at the same time, each in its own worktree.
> Each task is a thin tracer-bullet that crosses all the layers it touches (DB + service + UI), NOT a horizontal "all-DB-then-all-API" phase, so integration is proven early.
> A task starts only after every task in its `Depends on` has a **GREEN gate** and is merged; each wave's merged result is tested before the next wave starts.
> The `in-progress`/`in-review` status is read by the session-start hook to re-load context after compact, keep status up to date.

## Milestones
- M2: tách repo thành `be/` và `fe/`, dựng dashboard cho toàn bộ chức năng của ccw bằng shadcn và Origin UI (không chế component), phục vụ dưới `/ui/` từ binary Go.

> Status: `todo` / `in-progress` / `in-review` / `done` / `blocked`. Lifecycle: `todo → in-progress → in-review → done`. A task becomes `in-review` once its code+test are complete and merged (by `/ccf:cook`, or implemented directly in the session); only `/ccf:updatespec` writes `done` after `/ccf:check` passes.
> Write the status as a **bare word**, no `**bold**` around it. Emphasis carries no information and the status is matched as a whole word.
> Per-task detail in `task-NNN-*.md`.

> **Keep this file to the CURRENT iteration.** When every task of an iteration is `done`, `/ccf:updatespec` moves its sections verbatim into `.claude/plan/ARCHIVE.md` and `git mv`s its `task-NNN-*.md` files into `.claude/plan/archive/`. A closed row left here is counted as live work by the session-start and Stop hooks, while DELETING the history would lose a real record of what shipped and why. So archive, never delete.

<!-- Keep the status guidance ABOVE this line, never below "## Origin": archive retirement groups content from one "## Origin" heading to the next, and only text before the FIRST heading is never cut into ARCHIVE.md. -->

## Origin: Ổn định dia bridge và ccw, tương thích harness Claude Code, định tuyến kiểu router
Yêu cầu: làm bridge bền hơn, khớp hợp đồng của Claude Code, học claude-code-router (định tuyến theo loại request, fusion). Kế hoạch đã duyệt ở `~/.claude/plans/c-i-ti-n-gi-p-t-i-cozy-bubble.md`. Fusion nghĩa là chuỗi fallback model cộng vision. Cấu hình ở bảng `settings`, có route `requireAdmin` và tab dashboard.

## Task backlog: ổn định và định tuyến (in execution order)
| # | Slice | Layers | Gate (tests green) | Depends on | Status |
|---|-------|--------|--------------------|-----------|--------|
| 048 | Tách `assembleSSE` và sửa comment Bedrock | diabridge (refactor) | `go test -race -count=3 ./internal/diabridge/` | — | in-review |
| 049 | Bridge bền: timeout, event error, ping keepalive | diabridge | `go test -race ./internal/diabridge/` | 048 | in-review |
| 050 | Hủy theo context cho osascript và goroutine recover | diabridge | `go test -race -count=3 ./internal/diabridge/` | 049 | in-review |
| 051 | Dia bỏ các field đi cặp với beta | diabridge compat | `go test -race ./internal/diabridge/` | — | in-review |
| 052 | `HealAnthropic` giữ khối attribution đầu `system` | translate | `go test -race ./internal/translate/` | — | in-review |
| 053 | Hợp nhất hai danh sách retry | upstream + httpapi (refactor) | `go test -race ./internal/upstream/ ./internal/httpapi/ -run 'Failover|V1|Retry'` | — | in-review |
| 054 | Cooldown theo tài khoản cho 5xx và 529 | httpapi | `go test -race ./internal/httpapi/ -run 'Park|Failover'` | 053 | in-review |
| 055 | Stream cụt báo bằng event error cho caller Anthropic | httpapi | `go test -race ./internal/httpapi/ -run 'Proxy|Stream|Failover'` | 054 | in-review |
| 056 | Định tuyến theo loại request (backend) | store + httpapi + docs | `go test -race ./internal/httpapi/ -run 'Routing|AdminRoutes|OpenAPI'` | 053 | in-review |
| 057 | Tab định tuyến trên dashboard | fe | `pnpm -C fe lint && typecheck && test && build` | 056 | in-review |
| 058 | Chuỗi fallback model (backend) | store + httpapi | `go test -race ./internal/httpapi/ -run 'Fallback|Failover|AdminRoutes|OpenAPI'` | 056 | in-review |
| 059 | Vision fusion (backend) | httpapi | `go test -race ./internal/httpapi/ -run 'Vision|AdminRoutes|OpenAPI'` | 058 | in-review |
| 060 | Tab fallback và vision trên dashboard | fe | `pnpm -C fe lint && typecheck && test && build` | 057, 059 | in-review |
| 062 | Giữ nguyên tiền tố prompt để Dia cache được (turn system giữa hội thoại đổi tại chỗ, log tiền tố) | translate + diabridge | `go test -race ./internal/translate/ ./internal/diabridge/`, golden Zen không đổi | 052 | in-review |
| 061 | Đồng bộ spec và kiểm đầu cuối | spec + build nhúng | `bash scripts/ui-build.sh && bash scripts/check.sh` | 050, 051, 052, 054, 055, 057, 058, 059, 060, 062 | in-review |
| 063 | Sửa các lỗi BE mà `/ccf:check` tìm ra (timing thành field, log `req_id`, test 050 bắt được hồi quy) | diabridge + httpapi | `go test -race -count=3 ./internal/diabridge/`, `go test -race ./internal/httpapi/ -run 'Park|Fallback|Vision|Routing|Failover'` | 050, 054, 056, 058, 059 | in-progress |
| 064 | Sửa các lỗi FE mà `/ccf:check` tìm ra (bộ chọn model, `hasLoop`, nhãn tab, kiểm trình duyệt thật) | fe | `pnpm -C fe lint && typecheck && test && build` | 057, 060 | in-progress |
