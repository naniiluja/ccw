# Task 056: Định tuyến theo loại request (backend)

- **Vertical slice:** store (settings) + httpapi (phân loại, route, openapi) + docs
- **Depends on:** 053
- **Spec refs:** `architecture.md` (Where things go, Auth tiers: ghi cấu hình qua `requireAdmin`), `coding-conventions.md` (constructor `newX()`, handler mỏng), `error-handling.md`. Claude Code: https://code.claude.com/docs/en/llm-gateway-protocol (header `x-claude-code-request-class`, bật bằng `CLAUDE_CODE_GATEWAY_HINT_HEADERS=1`). claude-code-router v2.0.0 README (khóa `background`, `think`, `longContext`, `webSearch`, `image`)
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/httpapi/ -run 'Routing|AdminRoutes|OpenAPI'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Admin cấu hình được lớp request nào (`background`, `think`, `longContext`, `webSearch`, `image`) đi tới `provider/model` nào, và ccw áp cấu hình đó trước khi chọn tài khoản.

## Acceptance criteria (verifiable)
- [ ] `routing.go` (mới) có kiểu cấu hình lưu ở `settings` khóa `routing` (JSON), constructor `newX()` nếu có state, và hàm phân lớp request theo thứ tự: header `x-claude-code-request-class` (`auxiliary` và `compaction` thành `background`), rồi `thinking` bật, rồi ước lượng token vượt `longContextThreshold` (`translate.EstimateTokens`), rồi tool search, rồi khối ảnh.
- [ ] Lớp có map thì `v1Request.model` đổi sang model đích trước `selectTargets`; lớp không có map hoặc map rỗng giữ nguyên model; model có tiền tố `provider/` đã cố định thì không bị đổi nếu caller đã nêu rõ (quy tắc ghi trong comment).
- [ ] `GET /api/routing` (`requireToken`) và `POST /api/routing` (`requireAdmin`), giới hạn kích thước body, kiểm giá trị (`provider/model` hợp lệ, ngưỡng dương).
- [ ] `openapi.json` có hai route mới; `TestOpenAPIDocNamesEveryRoute` và `adminroutes_test.go` xanh.
- [ ] `docs/clients.md` ghi cách đặt `CLAUDE_CODE_GATEWAY_HINT_HEADERS=1` và nói rõ khi không có header thì phân lớp dựa vào thân request.
- [ ] Log sự kiện `proxy.route.class` ghi lớp và model đích (không ghi nội dung request).
- [ ] Ma trận EP/BVA: header thiếu, header lạ, cả `thinking` lẫn ảnh (thứ tự ưu tiên), ngưỡng đúng bằng, trên và dưới một token, cấu hình rỗng.

## Test first (write before implementing)
`routing_test.go`: phân lớp từng loại từ request mẫu; áp cấu hình đổi model; `POST` bằng API key (không phải admin) bị `403`. Đỏ trước khi cài.

## Files to touch
- be/internal/httpapi/routing.go (mới)
- be/internal/httpapi/routing_test.go (mới)
- be/internal/httpapi/server.go: đăng ký route
- be/internal/httpapi/v1.go: gọi bước định tuyến
- be/internal/httpapi/openapi.json
- be/internal/httpapi/adminroutes_test.go
- docs/clients.md

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài phân lớp, lưu cấu hình, route
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Tiền lệ lưu cấu hình: `rotation.go:36` (khóa `rotation:<provider>`), `setRotation` (`rotation.go:161`).
- Nếu cần helper SQL mới thì chỉ đặt trong `internal/store/settings.go`.
- `v1.go` chỉ thêm một lời gọi; logic nằm ở `routing.go`.
