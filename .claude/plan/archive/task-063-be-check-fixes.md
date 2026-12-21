# Task 063: Sửa các lỗi BE mà /ccf:check tìm ra

- **Vertical slice:** diabridge + httpapi (sửa theo review, không thêm tính năng)
- **Depends on:** 050, 054, 056, 058, 059
- **Spec refs:** `coding-conventions.md` (không thêm biến global thay đổi được trong code mới; tiêm qua field hoặc tham số), `logging.md` (trong request lấy logger từ context, `a.logFor(ctx)`), `testing.md` (test phải bắt được hồi quy)
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race -count=3 ./internal/diabridge/` xanh; `cd be && go test -race ./internal/httpapi/ -run 'Park|Fallback|Vision|Routing|Failover'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Đóng ba `FAIL:` BE của `/ccf:check` và các `WARN:` cùng loại: biến global timing của bridge, log thiếu `req_id`, và test của 050 không bắt được hồi quy.

## Acceptance criteria (verifiable)
- [ ] `handlerHeaderTimeout`, `firstByteTimeout`, `pingInterval` (`be/internal/diabridge/bridge.go`) không còn là biến package. Chúng là field của `Bridge`, `New` điền giá trị mặc định, `newHandlerClient` nhận timeout làm tham số, và `withTimings` trong `bridge_test.go` đặt field trên bridge của test thay vì ghi đè biến package. Giá trị mặc định không đổi (30 giây, 2 phút, 10 giây).
- [ ] `noteOverload` (`be/internal/httpapi/park.go`) nhận `ctx context.Context` làm tham số đầu và log `proxy.account.overload.park` qua `a.logFor(ctx)` với `fc.r.Context()`, nên dòng log mang `req_id`. Một test khẳng định dòng log đó có `req_id`, theo mẫu `TestV1LogLinesCarryTheRequestID`.
- [ ] Các log `proxy.route.config.bad` (`routing.go`), `proxy.fallback.config.bad` (`fallback.go`) và `proxy.vision.config.bad` (`vision.go`) lấy logger từ context của request qua `a.logFor(ctx)` thay vì `a.logger()`. `proxy.route.config.bad` được thêm vào danh sách sự kiện ở `.claude/rules/logging.md`.
- [ ] `TestFrontFaceBurstStartsOneRecoveryAtATime` (`recover_test.go`) đỏ khi bỏ cơ chế chặn `recovering.CompareAndSwap` trong `bridge.go`. Test đếm số goroutine phục hồi chạy song song (một `deliver` chặn cộng một bộ đếm tăng ở đầu goroutine) và khẳng định số đó bằng 1 trong một loạt request liên tiếp. Agent PHẢI chứng minh: thay `if b.recovering.CompareAndSwap(false, true) {` bằng `if true {` trong một bản sao tạm, chạy test, thấy ĐỎ; rồi hoàn lại, thấy XANH. Ghi cả hai kết quả vào Notes.

## Test first (write before implementing)
Viết lại `TestFrontFaceBurstStartsOneRecoveryAtATime` và chứng minh nó đỏ khi bỏ guard. Thêm test `req_id` cho log park. Hai thay đổi còn lại là refactor giữ hành vi, nên bộ test hiện có là cổng.

## Files to touch
- be/internal/diabridge/bridge.go
- be/internal/diabridge/bridge_test.go
- be/internal/diabridge/recover_test.go
- be/internal/httpapi/park.go
- be/internal/httpapi/proxy.go
- be/internal/httpapi/park_test.go
- be/internal/httpapi/routing.go
- be/internal/httpapi/fallback.go
- be/internal/httpapi/vision.go
- .claude/rules/logging.md

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Sửa tối thiểu
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- `bridge.go` đang 995 dòng, giới hạn 1000: đổi biến thành field không được thêm dòng ròng; nếu cần thì gom các hằng và field timing vào một struct nhỏ trong cùng file hoặc chuyển phần ghi log tiền tố sang file mới `be/internal/diabridge/prefix.go` (thêm vào danh sách file ở đây nếu làm).

## Result notes (agent)
- Guard-removal proof for `TestFrontFaceBurstStartsOneRecoveryAtATime`. The test's `deliver` clears the cooldown and records the peak of concurrent recoveries.
  - Copy of `be/` with `if b.recovering.CompareAndSwap(false, true) {` replaced by `if true {`: `go test -count=3 -run TestFrontFaceBurstStartsOneRecoveryAtATime ./internal/diabridge/` printed `--- FAIL: TestFrontFaceBurstStartsOneRecoveryAtATime ... peak concurrent recoveries = 11, want 1` and `FAIL`.
  - Real tree, same command: `ok  github.com/naniiluja/ccw/internal/diabridge 1.084s`.
- Timings are now `Bridge.timing` (type `timings`), defaults are constants; `bridge.go` is 997 lines, so `prefix.go` was not needed.
- `fallbacks`, `routing` and `vision` take `ctx` so their `config.bad` lines carry `req_id`.
