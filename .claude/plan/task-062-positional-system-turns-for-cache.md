# Task 062: Giữ nguyên tiền tố prompt để Dia cache được

- **Vertical slice:** translate (HealAnthropic) + diabridge (đo tính ổn định của tiền tố)
- **Depends on:** 052
- **Spec refs:** `architecture.md` (mục diabridge, turn `role:"system"`), `testing.md`, `logging.md`. Anthropic prompt caching: tiền tố được cache theo thứ tự `tools`, `system`, `messages`; đổi một byte ở giữa thì mọi thứ phía sau mất cache.
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/translate/ ./internal/diabridge/` xanh; `go test -race ./internal/httpapi/ -run 'Zen|Translate|Heal'` xanh (golden Zen không đổi); `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Hai request liên tiếp của cùng một hội thoại Claude Code qua `dia` chung một tiền tố dài nhất có thể, để tỉ lệ cache hit tăng từ khoảng 18 phần trăm.

## Bằng chứng gốc (đo trên phiên thật, không phải suy đoán)
Bản ghi phiên Claude Code qua `dia/claude-opus-5-5` cho thấy mỗi request có khoảng 213K token `fresh` không bao giờ được cache, còn phần được đọc từ cache chỉ khoảng 85K và chỉ nhích 51 đến 593 token mỗi lượt (request 19 đến 28: `read` 85651, 86244, 86295, 86346, rồi ghi lại cả 222K ở request 24 mà request 26 không đọc được). Tổng cả phiên: fresh 3.22M, write 0.47M, read 0.81M, tức 18.0 phần trăm, khớp 18.9 phần trăm ở bảng thống kê của ngài. Dạng "phần đầu ổn định và nhích dần, phần thân không bao giờ trúng" là dấu hiệu của một `system` bị nối thêm mỗi lượt.

Nguyên nhân tìm được: `foldSystemTurns` (`be/internal/translate/heal.go`) gộp MỌI turn `role:"system"` của hội thoại vào cuối `system` cấp trên. Claude Code chèn thêm turn `role:"system"` giữa hội thoại, nên `system` của request N+1 dài hơn request N và toàn bộ `messages` phía sau điểm đó mất tiền tố cache.

## Acceptance criteria (verifiable)
- [ ] Turn `system` hoặc `developer` đứng TRƯỚC mọi turn `user` hoặc `assistant` vẫn được gộp vào `system` cấp trên như hiện nay (chúng có mặt từ request đầu nên tiền tố ổn định).
- [ ] Turn `system` hoặc `developer` xuất hiện SAU turn đầu tiên của hội thoại không còn vào `system`. Nó được đổi tại chỗ thành khối `text` bọc trong `<system-reminder>`, bỏ `cache_control` của chính nó (tránh vượt 4 điểm đệm), và đặt vào turn `user` liền sau (sau các khối `tool_result` để không phá thứ tự bắt buộc của tool_result). Không có turn `user` liền sau (hết hội thoại, hoặc ngay sau là `assistant`) thì tạo một turn `user` mới tại đúng vị trí đó.
- [ ] Bất biến cache: với hai request cùng hội thoại, request sau có thêm turn `system` giữa hội thoại, kết quả heal của request sau bắt đầu bằng đúng byte của kết quả heal request trước cho `tools`, `system` và mọi message đứng trước vị trí chèn. Test khẳng định bằng so sánh tiền tố từng phần (tools, system, từng message).
- [ ] Khối attribution đầu `system` vẫn đứng đầu và riêng (kết quả task 052 không đổi); `TestAnEmptySystemTurn*` và các test của 052 vẫn xanh.
- [ ] `diabridge` log `diabridge.cache.prefix` mỗi request qua mặt sau, ghi `tools_sha`, `system_sha`, số message, vị trí message đầu tiên khác request trước, số điểm đệm `cache_control` (không log nội dung). Một test xác nhận chỉ số "message đầu tiên khác" bằng đúng vị trí chèn khi hai request chỉ khác một turn nối thêm.
- [ ] Golden Zen không đổi.

## Test first (write before implementing)
Trong `heal_test.go`: (1) turn system mở đầu vẫn vào `system`; (2) turn system giữa hội thoại thành khối user tại chỗ; (3) bất biến tiền tố giữa hai request; (4) turn system ngay sau `tool_use`, cạnh `tool_result`: tool_result vẫn đứng đầu turn user; (5) turn system ở cuối; (6) `cache_control` của khối chuyển đổi bị bỏ. Trong `bridge_test.go`: test log chỉ số tiền tố. Ma trận EP/BVA cho vị trí turn system (đầu, giữa, cuối, liên tiếp nhiều turn, rỗng). Đỏ trước khi cài.

## Files to touch
- be/internal/translate/heal.go
- be/internal/translate/heal_test.go
- be/internal/diabridge/bridge.go
- be/internal/diabridge/bridge_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Sửa `foldSystemTurns` theo tiêu chí, thêm log tiền tố ở mặt sau
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Cách đo lại sau khi nhúng: tính lại tỉ lệ từ bản ghi phiên (`usage` của từng lượt) bằng script trong Notes của task; mục tiêu là `read` tăng theo độ dài hội thoại thay vì kẹt ở khoảng 85K.
- Các nguồn gây mất cache khác chưa chứng minh, đừng sửa mù: `dropStaleThinking` chỉ bỏ `thinking` cấp request cho một request, `adaptThinking` ổn định theo budget. Log tiền tố sẽ cho thấy nếu còn điểm lệch khác.
- Cache_control dạng TTL 1h phụ thuộc beta header mà bridge bỏ; chưa đo, ghi vào Unknowns của lần kiểm thật.
