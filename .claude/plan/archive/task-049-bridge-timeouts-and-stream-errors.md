# Task 049: Bridge bền, timeout, event error và ping keepalive

- **Vertical slice:** diabridge mặt sau (client Dia, relay SSE, đường lỗi)
- **Depends on:** 048
- **Spec refs:** `error-handling.md` (không nuốt lỗi, relay lỗi upstream), `logging.md`, `architecture.md` (mục diabridge). Claude Code: https://code.claude.com/docs/en/llm-gateway-protocol (watchdog 20 giây, `ping`, stream cụt là dropped connection), https://platform.claude.com/docs/en/build-with-claude/streaming (event `error` trong stream)
- **MCP to use:** gopls, context7 (net/http Transport timeouts)
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/diabridge/` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Một handler Dia im lặng hay đứt giữa chừng không còn làm caller treo hay nhận stream cụt không dấu hiệu: bridge hết hạn đúng lúc, báo lỗi đúng shape Anthropic và giữ stream sống dưới watchdog của Claude Code.

## Acceptance criteria (verifiable)
- [ ] Bridge dùng một `http.Client` riêng (không phải `http.DefaultClient`) với `ResponseHeaderTimeout` và hạn chờ byte đầu; handler nhận kết nối mà không trả lời thì caller nhận `503` (để failover của ccw chuyển tài khoản) trong thời gian giới hạn, không treo.
- [ ] Đứt giữa stream (handler đóng kết nối sau khi đã gửi byte) khiến caller stream nhận một `event: error` với `data` dạng `{"type":"error","error":{"type":"overloaded_error","message":...}}` rồi stream đóng.
- [ ] Khi chờ lâu mà chưa có byte từ handler, bridge gửi `event: ping` mỗi khoảng 10 giây cho caller stream (dưới ngưỡng 20 giây), và dừng khi dữ liệu thật tới.
- [ ] Đọc body non-200 của handler có giới hạn kích thước; `bufio.Scanner` trong đường gộp SSE chịu được dòng lớn hơn 64 KiB thay vì trả `502 dia stream parse error`.
- [ ] Mọi lần hết hạn, đứt stream đều có log `slog` qua tên sự kiện `diabridge.<hành động>.<kết quả>` theo `logging.md`.

## Test first (write before implementing)
Trong `bridge_test.go` dựng handler giả bằng `httptest`: (a) nhận kết nối rồi ngủ quá hạn, mong 503; (b) gửi vài event rồi đóng đột ngột, mong `event: error` ở cuối; (c) giữ im lặng hơn khoảng ping, mong thấy `event: ping`; (d) trả dòng SSE 100 KiB, mong gộp thành công. Cả bốn đỏ trước khi cài.

## Files to touch
- be/internal/diabridge/bridge.go: client riêng, ping, event error, giới hạn đọc, buffer
- be/internal/diabridge/bridge_test.go: bốn test trên

## Steps (thin end-to-end slice)
1. Viết bốn test, xác nhận đỏ
2. Cài tối thiểu
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Hạn mức đặt thành hằng đặt tên cạnh `maxBody`, không thêm cờ cấu hình (YAGNI).
- Với caller không stream, lỗi giữa chừng vẫn trả `502` như hiện tại.
- Kiểm tay trên Dia thật (ngắt handler giữa lượt) ghi vào `Runtime evidence`.
