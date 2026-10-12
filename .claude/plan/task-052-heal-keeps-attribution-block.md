# Task 052: HealAnthropic giữ khối attribution đầu system

- **Vertical slice:** translate (heal request Anthropic)
- **Depends on:** —
- **Spec refs:** `architecture.md` (mục diabridge, turn `role:"system"`), `testing.md`. Claude Code: https://code.claude.com/docs/en/llm-gateway-protocol (khối attribution phải đứng đầu `system` ở entry riêng; `CLAUDE_CODE_ATTRIBUTION_HEADER=0` khi gateway định hình lại `system`)
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/translate/` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Khi `HealAnthropic` gộp các turn `system` vào field `system` cấp trên, khối attribution mà Claude Code đặt ở đầu vẫn là entry đầu tiên và riêng biệt.

## Acceptance criteria (verifiable)
- [ ] Request có `system` dạng mảng với entry đầu là khối attribution (văn bản bắt đầu bằng `x-anthropic-billing-header`) cộng một turn `system` trong `messages`: sau heal, entry đầu của `system` vẫn nguyên văn khối attribution và các nội dung gộp nằm sau nó.
- [ ] `system` dạng chuỗi (không mảng) giữ hành vi hiện có (`TestAStringSystemPromptLeadsTheFoldedTurns`).
- [ ] Nếu hành vi hiện tại đã đúng, task chốt bằng test và không đổi code.

## Test first (write before implementing)
Thêm test vào `heal_test.go` cho hai ca đầu; nếu xanh ngay trên code cũ thì giữ làm test đặc tả và đóng task bằng test, ghi rõ trong Notes.

## Files to touch
- be/internal/translate/heal.go
- be/internal/translate/heal_test.go

## Steps (thin end-to-end slice)
1. Viết test
2. Sửa `foldSystemTurns` (`heal.go:150`) nếu test đỏ
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- `HealAnthropic` chạy cho mọi provider dạng Anthropic, nên thay đổi ảnh hưởng toàn ccw; golden Zen không được đổi.
- Kiểm lại tiền tố khối attribution trong tài liệu hiện hành trước khi mã hóa vào test.

## Kết quả (ghi lại khi đóng task)

- Tiền tố `x-anthropic-billing-header:` đã đối chiếu tài liệu gateway hiện hành
  (https://code.claude.com/docs/en/llm-gateway-protocol, mục "System prompt attribution block"):
  khối attribution phải **đứng đầu** mảng `system` và **ở entry riêng**, vì `api.anthropic.com`
  gỡ nó theo vị trí; gộp nó vào block khác làm cả block đó bị gỡ. Đây cũng là tiền tố repo đã
  dùng ở `internal/store/filter.go:46` và `internal/filter/filter_test.go`.
- **Tiêu chí chính ĐÃ đúng sẵn trên code cũ.** `foldSystemTurns` chỉ `append` turn đã gộp vào
  sau `system` hiện có (`append(s, extra...)`), không reorder, không merge vào entry đầu; system
  dạng chuỗi cũng đã đặt block gốc ở đầu. Test `TestTheAttributionBlockStaysFirstWhenSystemTurnsAreFolded`
  là **test đặc tả**, chạy xanh ngay, không cần sửa cho tiêu chí này.
  (Bản test đầu tiên kỳ vọng thiếu entry `"base"` đã có sẵn trong mảng — lỗi của test, không phải
  của code; đã sửa kỳ vọng theo hành vi thật: `[attribution, base, style one, style two]`.)
- **Tìm ra một lỗi thật khi probe: turn `system` rỗng làm mất cả khối attribution.** Đoạn cũ là
  `if len(extra) == 0 { delete(in, "system") }` — nó xét `extra` (nội dung vừa gộp) chứ không xét
  `system` đã có. Với `system` là mảng chứa khối attribution cộng một turn `role:"system"` rỗng,
  `extra` rỗng nên **cả field `system` bị xoá**, mất luôn khối attribution. Đây đúng là cái
  "reshape system" mà tài liệu gateway cảnh báo. Đổi sang `len(prompt) == 0` trên prompt đã ghép,
  nên chỉ xoá khi request vốn không có system prompt nào để giữ (điều kiện cũ vẫn xanh:
  `TestAnEmptySystemTurnLeavesNoEmptyPrompt`).
- Bằng chứng không đổi hành vi khác: `go test -race ./internal/translate/ ./internal/httpapi/ -run 'Heal|Zen|Translate'`
  xanh (golden `testdata/zen/` không đổi, `git status` không liệt kê file golden); gate
  `go test -race ./internal/translate/` xanh; `gofmt -l be/internal/translate` rỗng; `go vet` sạch;
  `go test -race ./...` xanh cả 16 package.
