# Task 058: Chuỗi fallback model (backend)

- **Vertical slice:** store (settings) + httpapi (failover, route, openapi)
- **Depends on:** 056
- **Spec refs:** `architecture.md`, `error-handling.md` (chỉ retry lỗi tạm thời), `logging.md` (`proxy.fallback.*`), `coding-conventions.md`. claude-code-router README v3 ("ordered fallbacks")
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/httpapi/ -run 'Fallback|Failover|AdminRoutes|OpenAPI'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Khi mọi tài khoản của một model đều thất bại bằng lỗi tạm thời, ccw thử model kế tiếp trong chuỗi mà admin đã khai báo, thay vì trả lỗi ngay.

## Acceptance criteria (verifiable)
- [ ] Cấu hình `fallback` ở `settings`: bản đồ `model -> [provider/model, ...]`; `GET /api/fallback` (`requireToken`), `POST /api/fallback` (`requireAdmin`), có trong `openapi.json`.
- [ ] Failover chỉ chuyển sang model kế khi lỗi cuối là loại retry được (theo hàm chung của 053) hoặc mọi tài khoản đang park; lỗi nghiệp vụ (400, 401, 403) không chuyển.
- [ ] Chống vòng lặp và giới hạn độ sâu chuỗi; model đã thử không được thử lại trong cùng một request.
- [ ] Caller thấy model đích thật trong phản hồi theo `rewrite.go` (không đánh lừa caller về model).
- [ ] Log `proxy.fallback.start` và `proxy.fallback.done` kèm model nguồn và đích.
- [ ] Ma trận EP/BVA: chuỗi rỗng, một phần tử, vòng lặp A thành B thành A, độ sâu đúng bằng giới hạn, model đích bị tắt trong ccw.

## Test first (write before implementing)
`fallback_test.go`: upstream giả trả 503 cho model A, 200 cho B; vòng lặp; lỗi 400 không chuyển; API key không phải admin bị `403` khi ghi. Đỏ trước khi cài.

## Files to touch
- be/internal/httpapi/routing.go
- be/internal/httpapi/fallback.go (mới, nơi chứa logic chuỗi fallback)
- be/internal/httpapi/v1.go (hoặc file failover tương ứng, nơi vòng lặp tài khoản nằm)
- be/internal/httpapi/server.go
- be/internal/httpapi/openapi.json
- be/internal/httpapi/fallback_test.go (mới)

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài tối thiểu
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Chạm `routing.go` và `v1.go` nên phải sau 056 và cùng wave với 057 chỉ khi không đụng file chung (057 chỉ đụng `fe/`).
- Web search và hosted tool không áp dụng fallback chéo model (ghi rõ trong comment nếu gặp).
