# Task 061: Đồng bộ spec sau iteration định tuyến và ổn định

- **Vertical slice:** spec + build nhúng + kiểm đầu cuối
- **Depends on:** 050, 051, 052, 054, 055, 057, 058, 059, 060, 062
- **Spec refs:** toàn bộ `.claude/rules/*`, `CLAUDE.md`
- **MCP to use:** claude-in-chrome (kiểm đầu cuối)
- **Gate (must be GREEN before the next slice):** `bash scripts/ui-build.sh && bash scripts/check.sh` xanh; `wc -lc CLAUDE.md` dưới 200 dòng và 12KB
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Spec phản ánh đúng bridge bền hơn, hợp đồng với harness Claude Code và các tính năng định tuyến, fallback, vision, kèm số đo đã cập nhật.

## Acceptance criteria (verifiable)
- [ ] `architecture.md`: bản đồ file `internal/httpapi` thêm `routing.go`, `vision.go`, cập nhật mục diabridge (timeout, event error, ping, hủy theo context, field bị bỏ), sửa số đo (số file, dòng của `v1.go`, `quota.go`).
- [ ] `tooling.md`: lệnh đo nhanh cập nhật; ghi cách bật `CLAUDE_CODE_GATEWAY_HINT_HEADERS=1`.
- [ ] `testing.md`: số file và số test hiện tại; `debugging.md`: ghi bẫy mới nếu có.
- [ ] `CLAUDE.md` mục Current plan trỏ đúng, danh sách WARN cập nhật, vẫn dưới 200 dòng và 12KB.
- [ ] Kiểm đầu cuối bằng trình duyệt thật cho ba tab mới (bước tay), ghi kết quả vào `Runtime evidence` của 057 và 060.

## Test first (write before implementing)
Không có test tự động mới; cổng là `scripts/check.sh` và các test kiến trúc hiện có.

## Files to touch
- CLAUDE.md
- .claude/rules/architecture.md
- .claude/rules/tooling.md
- .claude/rules/testing.md
- .claude/rules/debugging.md
- .claude/rules/coding-conventions.md
- .claude/rules/error-handling.md
- .claude/rules/frontend.md
- .claude/rules/logging.md
- .claude/plan/PLAN.md

## Steps (thin end-to-end slice)
1. Đo lại số liệu bằng các lệnh ghi trong `tooling.md`
2. Sửa spec
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Spec dùng chung là hotspot nên gom vào task cuối này.
