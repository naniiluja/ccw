# Task 059: Vision fusion (backend)

- **Vertical slice:** httpapi (cấu hình + bước tiền xử lý request + gọi model vision)
- **Depends on:** 058
- **Spec refs:** `architecture.md` (Tool phía server, `websearch.Rewrite`), `logging.md` (log lời gọi qua ranh giới vào và ra kèm `duration_ms`), `error-handling.md`. claude-code-router README v3 ("Fusion vision, web search")
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/httpapi/ -run 'Vision|AdminRoutes|OpenAPI'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Request có ảnh gửi tới model không đọc được ảnh vẫn được trả lời: ccw nhờ một model vision đã cấu hình mô tả ảnh và đưa chữ mô tả vào request thay cho ảnh.

## Acceptance criteria (verifiable)
- [ ] Cấu hình `vision` ở `settings` (model mô tả, danh sách model đích không có vision hoặc cờ theo provider); `GET /api/vision`, `POST /api/vision` (`requireAdmin`), có trong `openapi.json`.
- [ ] `vision.go` (mới): phát hiện khối ảnh (Anthropic `image`, OpenAI `image_url`); nếu model đích không có vision và đã cấu hình model mô tả, gọi model mô tả qua đường nội bộ có sẵn, thay mỗi ảnh bằng một khối văn bản mô tả.
- [ ] Lỗi gọi model mô tả (hết hạn, 5xx) giữ nguyên request và log `proxy.vision.fail` (tên sự kiện theo mẫu `proxy.<miền>.<kết quả>`, đã ghi ở logging.md), không làm hỏng request chính.
- [ ] Giới hạn số ảnh và kích thước mỗi lần; vượt giới hạn thì bỏ qua fusion và log.
- [ ] Lời gọi model mô tả log vào và ra kèm `duration_ms`; không log nội dung ảnh hay mô tả.
- [ ] Ma trận EP/BVA: không ảnh, một ảnh, đúng giới hạn, vượt giới hạn, ảnh trong `tool_result`, model đích có vision (không can thiệp).

## Test first (write before implementing)
`vision_test.go`: model đích không vision nhận chữ mô tả thay ảnh; lỗi model mô tả giữ request; model có vision không bị đổi. Đỏ trước khi cài.

## Files to touch
- be/internal/httpapi/vision.go (mới)
- be/internal/httpapi/v1.go (một lời gọi duy nhất)
- be/internal/httpapi/adminroutes_test.go
- be/internal/httpapi/server.go
- be/internal/httpapi/openapi.json
- be/internal/httpapi/vision_test.go (mới)

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài tối thiểu
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Dùng mẫu `websearch.Rewrite` (`internal/websearch`) và `diabridge/search.go` cho việc chèn kết quả vào request.
- Biết model nào có vision: ưu tiên dữ liệu model sẵn có (`modelinfo.go`); chưa có thì cấu hình tường minh, không đoán theo tên.
