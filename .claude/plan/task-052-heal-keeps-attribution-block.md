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
