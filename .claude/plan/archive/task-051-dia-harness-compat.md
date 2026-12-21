# Task 051: Dia bỏ các field đi cặp với beta

- **Vertical slice:** diabridge compat (request rewrite)
- **Depends on:** —
- **Spec refs:** `architecture.md` (mục "Mặt sau dịch request cho khớp gateway", 400 giết listener). Claude Code: https://code.claude.com/docs/en/llm-gateway-protocol (cặp field và beta header, cách Claude Code tự hồi phục khi upstream từ chối effort hoặc thinking)
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/diabridge/` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** on

## Goal (one sentence)
Bridge không còn gửi cho gateway Dia các field chỉ hợp lệ khi đi cùng header beta mà bridge đã bỏ, để một request của Claude Code mới không làm handler trả 400 và chết listener.

## Acceptance criteria (verifiable)
- [x] `applyCompat` bỏ `context_management` ở cấp trên của body.
- [x] Bỏ `output_config.format` và `output_config.task_budget`, giữ `output_config.effort`; `output_config` rỗng sau đó thì bỏ cả field.
- [x] Trên mỗi tool, bỏ `strict`, `defer_loading`, `eager_input_streaming`; giữ `name`, `description`, `input_schema`.
- [x] Request không có các field này đi qua nguyên vẹn (byte so byte với test `TestBridgePassesTheBodyThroughUntouched`).
- [x] Ma trận EP/BVA trên `applyCompat`: body rỗng, field vắng, field có, `output_config` chỉ có effort, `output_config` có cả format lẫn effort, tools rỗng, tool lẫn tên PascalCase và tên thường.

## Test first (write before implementing)
Thêm vào `compat_test.go` ma trận trên bằng table-driven `t.Run`; các ca có field cần bỏ đỏ trước khi cài.

## Files to touch
- be/internal/diabridge/compat.go
- be/internal/diabridge/compat_test.go

## Steps (thin end-to-end slice)
1. Viết ma trận test, xác nhận đỏ
2. Cài tối thiểu trong `applyCompat`
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Danh sách field lấy từ tài liệu gateway của Claude Code; chưa đo trên gateway Dia thật. Việc kiểm trên Dia thật là bước tay: gửi một request có `context_management` qua bridge và ghi kết quả vào `Runtime evidence`; nếu Dia nhận được field thì có thể thu hẹp danh sách.
- Cách làm tuân `architecture.md`: gateway chỉ kiểm tên tool, nhưng lỗi 400 với field lạ chưa được đo, nên bỏ là lựa chọn an toàn.

## Implementation log
- Ma trận nằm trong `betaFieldCases` (biến bảng ở `compat_test.go`), một `t.Run` mỗi ca; 5 ca đỏ trước khi cài: `context_management`, hai ca `output_config`, và hai ca tool.
- `stripBetaFields` chạy **sau** `adaptThinking` trong `applyCompat`, vì `adaptThinking` thay thế cả `output_config` khi gặp budget cố định. Ca `a fixed thinking budget still lands on an effort level` giữ thứ tự này: nếu đảo, effort do bridge sinh ra không còn ai dọn.
- Field của tool bị bỏ trong `renameTools`, ngay cạnh chỗ đổi tên, nên chỉ áp cho tool sống sót whitelist (tool bị bỏ vì trùng tên hoặc không có đối chiếu không cần dọn) và chạy cho cả tool thật lẫn tool mượn slot.
- Hai bảng `droppedOutputConfig` và `droppedToolFields` là `var` gần kiểu dùng, đúng quy ước repo; chúng không đổi được nên vẫn an toàn với luật cấm biến global thay đổi được.
- Chưa đo trên Dia thật, xem `Runtime evidence`.
