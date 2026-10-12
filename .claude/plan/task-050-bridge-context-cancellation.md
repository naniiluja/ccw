# Task 050: Hủy theo context, osascript và goroutine recover

- **Vertical slice:** diabridge (vòng đời bridge, recover)
- **Depends on:** 049
- **Spec refs:** `coding-conventions.md` (`context.Context` tham số đầu), `architecture.md` (mục "Tự phục hồi", "Các lời gọi chờ nhau")
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race -count=3 ./internal/diabridge/` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Khi caller bỏ cuộc hoặc bridge tắt, việc gõ phím vào Dia và goroutine chờ gateway dừng ngay thay vì chạy hết 45 giây.

## Acceptance criteria (verifiable)
- [ ] `runDia` (`recover.go`) dùng `exec.CommandContext`; hủy context làm `osascript` dừng.
- [ ] Goroutine bắt đầu phục hồi ở mặt trước (`bridge.go:177-181`) dùng context gắn vào vòng đời bridge; `Close` hủy nó, và nhiều request liên tiếp không sinh thêm goroutine chạy song song vượt số cho phép.
- [ ] `waitFor` trả sớm khi context của caller bị hủy giữa lúc đang gõ phím, không đợi đến hết chuỗi lệnh.
- [ ] Test hiện có (`TestConcurrentCallersShareOneTypingAttempt`, `TestWaitForStopsWhenTheCallerGivesUp`) vẫn xanh.

## Test first (write before implementing)
Thêm test dùng runner giả (tiêm hàm chạy lệnh) kiểm: hủy context thì lệnh nhận tín hiệu hủy; `Close()` làm goroutine thoát (đếm bằng `runtime.NumGoroutine` hoặc kênh báo); N request front liên tiếp không tạo hơn một lần phục hồi đang chạy. Đỏ trước khi cài.

## Files to touch
- be/internal/diabridge/recover.go
- be/internal/diabridge/bridge.go
- be/internal/diabridge/recover_test.go
- be/internal/diabridge/bridge_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài tối thiểu
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Không đổi chuỗi phím của `recoverScript` trong task này (đã được test `TestTheRecoveryKeystrokesRunBridgeSpaceDownEnter` khóa).
- Hằng số `recoverWait`, `recoverCooldown` giữ nguyên.
