# Task 062: Giữ nguyên tiền tố prompt để Dia cache được

- **Vertical slice:** translate (HealAnthropic) + diabridge (compat, đo tính ổn định của tiền tố)
- **Depends on:** 052
- **Spec refs:** `architecture.md` (mục diabridge, turn `role:"system"`), `testing.md`, `logging.md`. Nguồn chính thức: https://platform.claude.com/docs/en/build-with-claude/prompt-caching (thứ tự `tools`, `system`, `messages`; đổi một tầng thì mất cache mọi tầng sau; đổi tham số thinking làm mất cache `messages`), https://platform.claude.com/docs/en/build-with-claude/mid-conversation-system-messages (nối thêm system message giữ nguyên tiền tố, sửa `system` cấp trên làm mất mọi thứ sau; quy tắc vị trí; cách thay thế cho backend từ chối role này), https://code.claude.com/docs/en/llm-gateway-protocol (gateway phải chuyển `cache_control` nguyên vẹn, không đổi `system` dạng khối thành chuỗi, không gộp hay chèn trước khối attribution).
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/translate/ ./internal/diabridge/` xanh; `go test -race ./internal/httpapi/ -run 'Zen|Translate|Heal'` xanh (golden Zen không đổi); `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Hai request liên tiếp của cùng một hội thoại Claude Code qua `dia` chung một tiền tố dài nhất có thể, để tỉ lệ cache hit tăng từ khoảng 18 phần trăm.

## Bằng chứng gốc (đo trên phiên thật)
Bản ghi phiên Claude Code qua `dia/claude-opus-5-5` cho thấy mỗi request có khoảng 213K token `fresh` không bao giờ được cache, còn phần được đọc từ cache chỉ khoảng 85K và chỉ nhích 51 đến 593 token mỗi lượt (request 19 đến 28). Tổng cả phiên: fresh 3.22M, write 0.47M, read 0.81M, tức 18.0 phần trăm, khớp 18.9 phần trăm ở bảng thống kê. Các lượt `dia` đều ghi vào tầng `ephemeral_5m`, trong khi lượt đi thẳng Anthropic ghi `ephemeral_1h`.

Nguyên nhân chính (đã khớp tài liệu, chưa đo byte): `foldSystemTurns` (`be/internal/translate/heal.go`) gộp MỌI turn `role:"system"` vào cuối `system` cấp trên. Tài liệu mid-conversation-system-messages nói rõ sửa `system` cấp trên làm mất cache mọi thứ sau nó, còn nối thêm system message thì giữ nguyên tiền tố.

Nguyên nhân phụ có thể có (chưa đo, nên kiểm bằng log của task này): khối attribution đầu `system` (`x-anthropic-billing-header: cc_version=...; cch=...`). Tài liệu nói từ Claude Code v2.1.181 nó ổn định trong một hội thoại, nhưng issue anthropics/claude-code#68900 và #50085 và claude-code-router#1372 báo `cch` đổi theo request ở vài bản và làm mất cache trên provider ngoài Anthropic. Anthropic API tự gỡ khối này theo vị trí; Vertex của Dia thì không.

## Acceptance criteria (verifiable)
- [ ] Turn `system` hoặc `developer` đứng TRƯỚC mọi turn `user` hoặc `assistant` vẫn được gộp vào `system` cấp trên như hiện nay (có từ request đầu nên tiền tố ổn định).
- [ ] Turn `system` hoặc `developer` xuất hiện SAU turn đầu tiên không còn vào `system`. Nó được đổi tại chỗ thành một khối `text` riêng, bọc trong `<system-reminder>`, bỏ `cache_control` của chính nó (tránh vượt 4 điểm đệm), và nối vào CUỐI turn `user` đứng ngay trước nó, sau mọi khối `tool_result` (đúng cách tài liệu hướng dẫn cho backend không nhận role `system`). Không có turn `user` đứng trước (system nằm sau `assistant` hoặc ở đầu danh sách còn lại) thì tạo một turn `user` mới tại đúng vị trí đó. Mỗi turn system là một khối riêng, không gộp với chữ của người dùng, và byte của khối không đổi ở các request sau.
- [ ] Bất biến cache: với hai request cùng hội thoại, request sau thêm một turn `system` giữa hội thoại, kết quả heal của request sau bắt đầu bằng đúng chuỗi byte của `tools`, `system` và mọi khối đứng trước điểm chèn của kết quả heal request trước. Test khẳng định bằng so sánh tiền tố từng phần.
- [ ] Mặt sau diabridge bỏ khối `system` có văn bản bắt đầu bằng `x-anthropic-billing-header:` khỏi request gửi tới gateway Dia (Vertex không tự gỡ nó như Anthropic API; bỏ đi không mất gì và loại nguy cơ `cch` đổi theo request). Khối này vẫn đứng đầu và nguyên vẹn ở mọi provider Anthropic thật (kết quả task 052 không đổi). `system` còn lại giữ nguyên dạng mảng khối.
- [ ] Việc viết lại của bridge phải tất định: cùng một request vào thì ra đúng cùng byte (đổi tên tool, `thinking` sang `adaptive`, bỏ field beta). Test gọi `applyCompat` hai lần trên hai bản sao và so sánh byte, thêm một ca mà request sau chỉ khác ở phần nối thêm cuối `messages`.
- [ ] `diabridge` log `diabridge.cache.prefix` mỗi request qua mặt sau, KHÔNG log nội dung: `tools_count`, `tools_sha`, `system_sha`, `attribution_sha` (băm của khối system đầu tiên, hoặc rỗng nếu không có), `thinking_sha`, `messages`, `first_diff` (vị trí khối đầu tiên khác so với request liền trước cùng model, hoặc -1 nếu request này mở rộng thuần túy request trước), số điểm đệm `cache_control` và số điểm có `ttl` 1h. Một test xác nhận `first_diff` bằng đúng vị trí chèn khi hai request chỉ khác một turn nối thêm, và bằng vị trí mới khi một tầng phía trước bị đổi.
- [ ] Golden Zen không đổi.

## Test first (write before implementing)
Trong `heal_test.go`: turn system mở đầu vẫn vào `system`; turn system giữa hội thoại thành khối text cuối turn user liền trước, sau `tool_result`; hai turn system liên tiếp thành hai khối riêng; turn system sau `assistant` thành turn user mới; bất biến tiền tố giữa hai request; `cache_control` của khối chuyển đổi bị bỏ. Trong `compat_test.go`: bỏ khối attribution ở mặt sau nhưng mảng `system` còn lại nguyên; tính tất định. Trong `bridge_test.go`: log chỉ số tiền tố và `first_diff`. Ma trận EP/BVA cho vị trí turn system (đầu, giữa, cuối, liên tiếp, rỗng, ngay sau `tool_result`). Đỏ trước khi cài.

## Files to touch
- be/internal/translate/heal.go
- be/internal/translate/heal_test.go
- be/internal/diabridge/compat.go
- be/internal/diabridge/compat_test.go
- be/internal/diabridge/bridge.go
- be/internal/diabridge/bridge_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Sửa `foldSystemTurns`, thêm bước bỏ khối attribution ở mặt sau, thêm log tiền tố
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Cách đo lại sau khi nhúng: tính tỉ lệ từ `usage` của từng lượt trong bản ghi phiên (`~/.claude/projects/<dự án>/<phiên>.jsonl`, các dòng `assistant` có `message.usage`), tỉ lệ = `cache_read / (input + cache_creation + cache_read)`. Kiểm chuỗi theo issue anthropics/claude-code#81967: `cache_read(next)` phải bằng `cache_read(prev) + cache_creation(prev)`; request nào lệch thì đối chiếu `first_diff` ở log tiền tố.
- Các nguyên nhân khác đã biết từ nguồn nhưng nằm ngoài phạm vi ccw, đừng sửa mù: danh sách `tools` đổi giữa phiên (LSP, tool nạp trễ; issue #81967), khối `<system-reminder>` do Claude Code tự chèn (issue #99341, biến `CLAUDE_CODE_DISABLE_ATTACHMENTS`, chưa kiểm), hook `additionalContext` đổi lịch sử (issue #83913), `cch=` trong kết quả công cụ (issue #40652).
- Tầng TTL: đối chiếu transcript cho thấy `dia` ghi `ephemeral_5m` còn Anthropic thật ghi `ephemeral_1h`; log tiền tố đếm số điểm `ttl` 1h Claude Code gửi tới. Chưa có bằng chứng Vertex của Dia nhận `ttl:"1h"`, và một 400 sẽ làm chết listener của handler, nên KHÔNG nâng TTL trong task này. Ghi thành WARN nếu log cho thấy Claude Code có gửi `ttl` mà gateway trả về tầng 5m.
- `dropStaleThinking` (heal.go) xóa `thinking` của đúng một request trong vòng lặp công cụ; tài liệu nói đổi tham số thinking làm mất cache `messages`, nên `thinking_sha` trong log sẽ cho thấy nếu đây là nguồn mất cache còn lại.
- Sonnet 5 không nhận role `system` giữa hội thoại nên chuyển đổi tại chỗ ở đây an toàn cho mọi model; không đổi sang chuyển nguyên role vì chưa đo gateway Dia có nhận hay không.
