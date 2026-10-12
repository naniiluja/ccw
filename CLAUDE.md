# ccw

> Managed by **CCF (Claude Context First)**. Workflow: Explore → Plan → Implement → Commit.
> **Parallel by waves**: tasks with no declared dependency, shared file or shared hotspot run at the same time, each in its own isolated git worktree, and every wave is merged only after a preflight check and a full test run on the merged result. Everything else waits for the wave before it.
> Ground every design decision in Context7 + Microsoft Learn.
> Keep this spec always fresh with `/ccf:updatespec`.

## What this is
ccw là một credential proxy cho các nhà cung cấp LLM, viết bằng Go. Nó giữ credential của nhiều tài khoản trên một máy và phục vụ tất cả sau một base URL `/v1`. Request nêu model (`groq/llama-3.3-70b-versatile` hoặc chỉ `llama-3.3-70b-versatile`), ccw chọn provider và tài khoản, xoay vòng và failover giữa các tài khoản, dịch shape giữa OpenAI Chat Completions, Anthropic Messages, Responses và Gemini khi cần.

Kèm theo: đăng nhập dashboard bằng **mật khẩu** (`CCW_PASSWORD` tối thiểu 12 ký tự, hoặc tự sinh ở lần chạy đầu và in một lần; chỉ lưu bản băm PBKDF2; `-reset-password` để thay) có `LoginGuard` chặn đoán mò; API key với giới hạn RPM và danh sách model; máy chủ MCP tại `/mcp`; blacklist field; drift detection và AI drift review; log lỗi upstream và AI error review; theo dõi quota, claim reset và usage; web search và tool phía server; OpenCode Zen; **Dia** (package `diabridge`, chi tiết ở `architecture.md`). Dashboard là SPA React ở `fe/`, build xong được nhúng vào binary và phục vụ công khai tại `/ui/` (package `webui`); `/` chuyển sang `/ui/`. Phân phối dưới dạng binary Go qua gói npm `ccw-gateway`.

Đã gỡ khỏi source (đừng tìm, đừng khôi phục): contract lab và switcher (`internal/contract`, `X-Ccw-Trace`, `contract-reset`), notify (Telegram, webhook), ranking (`CCW_ARENA_URL`), đăng nhập TOTP, cờ `trusted` của API key.

## Repo layout
Repo chia hai phần: `be/` giữ module Go (`github.com/naniiluja/ccw`, `be/go.mod`, `be/go.sum`, `be/staticcheck.conf`), 16 package, 86 file `.go` không test (khoảng 27k dòng); `fe/` giữ dashboard React (141 file `ts`/`tsx` không test, 16 file test), bản build được copy vào `be/internal/webui/static/` (gitignore trừ `.gitkeep`) bởi `scripts/ui-build.sh`. Git ở root; gốc giữ `CLAUDE.md`, `.claude/`, `.github/`, `scripts/`, `npm/`, `docs/`, `LICENSE`.
Các đường dẫn trong `.claude/rules/*` tính từ `be/` trừ khi có tiền tố `fe/`, `scripts/`, `npm/`, `.github/` hoặc `.claude/`.
- `cmd/ccw/`: entrypoint, flag, mật khẩu lần đầu, `http.Server` (`IdleTimeout`), test bảo vệ bản phát hành.
- `internal/httpapi/` (29 file): route, middleware auth, `/v1` và failover, proxy, rotation, định tuyến theo lớp request, fallback, vision, park tài khoản, `/api/*`, `/mcp`, quota, drift, errors. Bản đồ file ở `architecture.md`. Chỉ `cmd/ccw` được import nó.
- `internal/translate/`: dịch request/response giữa các shape. `internal/store/`: SQLite, mọi SQL, schema đánh số bằng `PRAGMA user_version`.
- `internal/webui/`: nhúng và phục vụ SPA. `internal/auth/` (mật khẩu, session, `LoginGuard`), `provider/`, `filter/`, `drift/`, `oauth/`, `upstream/`, `usage/`, `servertools/`, `websearch/`, `zen/`: xem `architecture.md`. `internal/diabridge/`: cầu nối hai đầu cho provider `dia`, xem mục riêng trong `architecture.md`.
- `scripts/check.sh`: mọi cổng (gofmt, vet, staticcheck, gocyclo, `go test -race`), CI chạn y hệt; cổng Go chạy trong `be/`, cổng FE chạy khi có `fe/package.json`. `scripts/ui-build.sh`: build `fe/` rồy copy vào `be/internal/webui/static/`. `scripts/dia-patch.sh`: vá `handler` của Dia (idempotent, cần `sudo` vì TCC chặn sửa bundle đã ký; chạy lại sau mỗi lần Dia tự cập nhật). `be/staticcheck.conf`: bộ check.
- `npm/ccw-gateway/`, `scripts/npm-build.sh`: đóng gói npm đa nền tảng.

## Rules (imported, chi tiết ở .claude/rules/)
> Keep this file < 200 lines AND < 12KB, whichever binds first. Check both with `wc -lc CLAUDE.md`, not by eye: a low line count can still hide a heavy single line.
> Luật trong `naming`, `coding-conventions`, `architecture`, `error-handling`, `logging`, `testing`, `tech-stack` ghi cách kiểm: `[tool]` là cổng tự động của `bash scripts/check.sh`, `[review]` là hướng dẫn kèm lệnh kiểm. `git-workflow`, `tooling`, `debugging` là quy trình. Chạy `bash scripts/check.sh` trước mỗi commit.
@.claude/rules/tech-stack.md
@.claude/rules/architecture.md
@.claude/rules/frontend.md
@.claude/rules/naming.md
@.claude/rules/coding-conventions.md
@.claude/rules/logging.md
@.claude/rules/testing.md
@.claude/rules/error-handling.md
@.claude/rules/debugging.md
@.claude/rules/tooling.md
@.claude/rules/git-workflow.md

## Current plan
Iteration "Ổn định dia bridge và ccw" (task 048 đến 062, `.claude/plan/PLAN.md`) đã code xong và đang chờ `/ccf:check`; chỉ sau đó mới đánh dấu `done`. Nội dung: bridge Dia bền hơn (timeout, `event: ping`/`event: error`, hủy phục hồi theo context, bỏ field beta), `foldSystemTurns` giữ prefix prompt ổn định để cache, danh sách retry chung `upstream.RetryableStatus`, park tài khoản (`park.go`), định tuyến theo lớp request (`routing.go`), fallback (`fallback.go`), vision (`vision.go`) và ba tab mới ở trang Providers. Hai iteration trước (tinh gọn ccw 19 task, dashboard 032 đến 046) đã `done`, lưu ở `.claude/plan/ARCHIVE.md` (task file ở `.claude/plan/archive/`; không xóa). Kế hoạch mới đi qua `/ccf:plan`, chạy bằng `/ccf:cook`.
Việc còn mở (đều là `WARN:`, chưa thành task):
- Cache của Dia: Dia ghi tầng TTL 5 phút, Anthropic trực tiếp ghi 1 giờ. Không nâng TTL khi chưa có bằng chứng Vertex của Dia nhận `ttl:"1h"`, vì một `400` giết listener của handler. Hai sửa phía Dia (051 field beta, 062 prefix ổn định) chưa đo trên một turn Dia thật; tỷ lệ cache hit trước đó là 18 phần trăm. Phương án phía client: `CLAUDE_CODE_ATTRIBUTION_HEADER=0`.
- Sau một `429`, ccw gọi thêm một lần upstream không có model (agent 058 thấy, chưa điều tra).
- `event: error` khi luồng bị cắt chỉ phủ đường relay nguyên vẹn (`streamBody`), chưa phủ đường stream đã dịch shape.
- Ba tab Định tuyến, Fallback, Vision chưa được bấm thử trên trình duyệt thật; `vision` cần danh sách `noVision` khai tường minh vì `modelinfo.go` không có dữ liệu ảnh. Header `x-claude-code-request-class` chỉ có khi client đặt `CLAUDE_CODE_GATEWAY_HINT_HEADERS=1`, không thì phân lớp từ body.
- Test của task 050 chưa từng thấy đỏ (chúng lỗi biên dịch trước khi chạy).
- `internal/httpapi/proxy.go` bỏ qua lỗi của `copyFlushing` mà không log; comment cũ ở `internal/auth/config.go`.
- `-reset-password` chưa thu hồi session đang sống.
- Ngoài phạm vi của dashboard: sửa web search, múi giờ và đổi mật khẩu từ UI (trang Settings chỉ đọc, `GET /api/settings`); cập nhật `openapi.json` cho `/api/*`; cookie session luôn `Secure: true` (`internal/httpapi/auth.go`), nên đổi sang theo `requestIsTLS` như cookie thiết bị.
- `GET /api/settings` không bao giờ báo `authMode: "token"` (chỉ `password` hoặc `none`, `settings.go`).
- Lỗi chập chờn chưa bắt được tên: `go test -race ./internal/httpapi` đỏ thỉnh thoảng ở lần chạy đầu của `scripts/check.sh` hoặc script tích hợp wave (chạy lại xanh, 3 lần liên tiếp không tái hiện); thỉnh thoảng một test FE ở `fe/src/pages/keys/keys.test.tsx` hoặc `fe/src/pages/drift/drift.test.tsx` đỏ.
- Dashboard: bộ chọn loại tài khoản dựng từ `RadioGroup`, chưa phải `@originui/comp-163`; ví dụ Codex và OpenAI ở trang Settings chưa lấy từ `docs/clients.md`; lỗi tiếng Anh của server hiện nguyên văn; chi tiết lỗi upstream không có "số lần thử" (backend ghi mỗi lần thử một dòng); các form đơn giản chưa dùng zod (danh sách ngoại lệ ở `frontend.md`).
- `dia`: vá Dia là việc thủ công có chủ đích. `scripts/dia-patch.sh` cần `sudo` (TCC chặn ghi bundle đã ký) và phải chạy lại sau mỗi lần Dia tự cập nhật, nếu không bridge trả `503` kèm lời nhắc gõ 'bridge' trong Dia. Bật persistent bridge mode bằng cách gõ `bridge` hoặc `ccw` trong một tab Dia; handler giữ cổng và token sống liên tục cho tới khi bấm Stop trong Dia. Chat thường ở tab khác không bị ảnh hưởng.
- Bridge không có watchdog: nếu handler của Dia chết giữa chừng thì mặt sau trả `502 dia handler unreachable` cho tới lần chat kế tiếp trong Dia. Cân nhắc hẹn giờ dọn file gateway cũ nếu thấy file ấy lâu không đổi gây khó chẩn đoán.
