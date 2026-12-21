# Task 054: Cooldown theo tài khoản cho 5xx và 529

- **Vertical slice:** httpapi (park, failover, header phản hồi)
- **Depends on:** 053
- **Spec refs:** `error-handling.md`, `logging.md` (sự kiện `proxy.account.*`), `architecture.md` (`park.go`). Claude Code: https://code.claude.com/docs/en/errors (retry 10 lần, `retry-after` trên 60 giây dừng retry, `x-should-retry`). LiteLLM: https://docs.litellm.ai/docs/routing (`allowed_fails`, `cooldown_time`) và các lỗi đã biết ở issues 40405, 45645
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/httpapi/ -run 'Park|Failover'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Một tài khoản liên tục trả 5xx hoặc 529 bị đặt ra ngoài vòng xoay một lúc, kể cả khi chỉ có một tài khoản, để request sau không phải trả thêm một vòng thử vô ích.

## Acceptance criteria (verifiable)
- [ ] `park.go` có bộ đếm lỗi theo (tài khoản, model); đạt ngưỡng lỗi trong cửa sổ thì park đến hết thời hạn cooldown, lấy `Retry-After` của upstream nếu có và hợp lệ, không thì dùng mặc định có tên.
- [ ] Lỗi xảy ra giữa stream (sau khi đã gửi byte cho caller) không bị tính vào tài khoản dự phòng đã được thử sau đó.
- [ ] Khi mọi tài khoản đều đang park, phản hồi cho caller mang `Retry-After` là số nguyên giây không quá 60 và giữ nguyên `x-should-retry` của upstream nếu có.
- [ ] Park hết hạn thì tài khoản được thử lại; một thành công xóa bộ đếm.
- [ ] Hành vi 429 hiện có (`parkAccount`) không đổi.
- [ ] Ma trận EP/BVA trên chữ ký công khai mới (ngưỡng, cửa sổ, `Retry-After` thiếu, `0`, âm, quá lớn, ngày HTTP).

## Test first (write before implementing)
Test trong `park_test.go` và `failover_test.go`: N lần 503 liên tiếp thì lần sau bị bỏ qua; một lần 200 xóa bộ đếm; `Retry-After: 120` bị kẹp về 60 khi trả cho caller; một tài khoản duy nhất vẫn bị park; lỗi giữa stream không đổ lên tài khoản kế. Đỏ trước khi cài.

## Files to touch
- be/internal/httpapi/park.go
- be/internal/httpapi/proxy.go
- be/internal/httpapi/park_test.go
- be/internal/httpapi/failover_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Mở rộng `park.go`, nối vào `noteRefusal` (`proxy.go:702`)
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Không thêm vào `v1.go` (916 dòng); giữ logic trong `park.go`.
- Ngưỡng và thời hạn mặc định là hằng đặt tên, chưa cấu hình được (YAGNI).
