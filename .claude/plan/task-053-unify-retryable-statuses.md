# Task 053: Hợp nhất hai danh sách retry

- **Vertical slice:** upstream + httpapi (refactor, giữ hành vi sau khi chốt 409)
- **Depends on:** —
- **Spec refs:** `error-handling.md` (chỉ retry lỗi tạm thời, chính sách ở `retryable`), `coding-conventions.md` (file `.go` dưới 1000 dòng, gocyclo 30)
- **MCP to use:** gopls (tham chiếu `retryable`, `retryableStatus`)
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/upstream/ ./internal/httpapi/ -run 'Failover|V1|Retry'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Chỉ còn một nguồn quyết định trạng thái HTTP nào được retry, thay cho `upstream.retryable` (không 409) và `httpapi.retryableStatus` (có 409) đang lệch nhau.

## Acceptance criteria (verifiable)
- [ ] `retryableStatus` (`be/internal/httpapi/v1.go:878`) và `retryable` (`be/internal/upstream/client.go:45`) dùng chung một hàm; quyết định về 409 được ghi trong comment kèm lý do.
- [ ] Bảng test table-driven phủ 200, 400, 401, 404, 409, 429, 500, 502, 503, 529 cho hàm chung.
- [ ] `be/internal/httpapi/v1.go` ngắn đi so với 916 dòng.
- [ ] Mọi test failover hiện có xanh, golden Zen không đổi.

## Test first (write before implementing)
Viết bảng test cho hàm chung (đỏ vì hàm chưa tồn tại), kèm test đặc tả hành vi 409 hiện tại ở cả hai nơi để lộ rõ chỗ lệch trước khi chọn.

## Files to touch
- be/internal/upstream/client.go
- be/internal/httpapi/v1.go
- be/internal/httpapi/failover.go
- be/internal/upstream/client_test.go
- be/internal/httpapi/failover_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ và lộ chỗ lệch
2. Chọn một nguồn, sửa hai chỗ gọi
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Đã đo (agent wave 1 đọc được rồi mất worktree, số đo có giá trị):
  - `retryable(status int)` ở `be/internal/upstream/client.go:45` trả true cho 429, 500, 503. Một chỗ gọi: `do` (`client.go:106`), hàm này phục vụ `getModels` (`v1.go:640`, 2 lần thử), `send` (`v1.go:851`, 1 lần thử), `quota.go:523` và ba chỗ trong `providers.go` (2 lần thử).
  - `retryableStatus(code int)` ở `be/internal/httpapi/v1.go:878` trả true cho 429, 500, 503, 409. Hai chỗ gọi: `be/internal/httpapi/failover.go:74` và `:79`, trong vòng failover theo tài khoản.
  - 502 và 529 không nằm trong quyết định retry nào. 529 chỉ xuất hiện ở `be/internal/translate/response.go:74` (đổi thành `overloaded_error` cho caller), không quay lại chính sách retry.
  - Hành vi 409 đã được test khoá: `failover_test.go:64` ("conflict first moves on", 2 tài khoản, tài khoản đầu trả 409) khẳng định lời gọi chuyển sang tài khoản thứ hai. Bỏ 409 khỏi phía httpapi làm đỏ test này; đưa 409 vào phía `upstream` nghĩa là `upstream.Do` bắt đầu retry 409 mà vòng failover cố ý không chuyển.
  - `be/internal/httpapi/v1.go` dài 916 dòng tại base `a6d4b80`.
- Báo cáo slice 2: `upstream/client.go:45` chỉ gồm 429, 500, 503; `v1.go:878` thêm 409.
- Đây là refactor tách khỏi 054 (feature cooldown).
