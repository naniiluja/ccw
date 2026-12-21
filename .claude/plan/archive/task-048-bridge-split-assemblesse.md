# Task 048: Tách assembleSSE và sửa comment Bedrock

- **Vertical slice:** diabridge (refactor, giữ hành vi)
- **Depends on:** —
- **Spec refs:** `coding-conventions.md` (gocyclo tối đa 30, refactor tách riêng khỏi feature), `testing.md` (refactor viết test đặc tả trước, `-count=3`), `architecture.md` (mục diabridge, Dia chỉ đi Vertex)
- **MCP to use:** gopls (tham chiếu `assembleSSE`)
- **Gate (must be GREEN before the next slice):** `cd be && go test -race -count=3 ./internal/diabridge/` xanh; `gocyclo` của `assembleSSE` và các hàm con dưới 20; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Hạ độ phức tạp của `assembleSSE` (đang 29, ngưỡng 30) bằng cách tách thành các bước có tên mà không đổi hành vi, và bỏ các comment nhắc Bedrock sai sự thật.

## Acceptance criteria (verifiable)
- [ ] `assembleSSE` (`be/internal/diabridge/bridge.go:332`) được tách thành các hàm bước (đọc event, gộp content block, dựng phản hồi) và mỗi hàm có cyclomatic không quá 20.
- [ ] Test đặc tả phủ các nhánh hiện chưa có test: status non-200, event `ping`, event `error`, `message_delta` thiếu, stream cụt giữa block, tool_use JSON cụt (đã có `TestATruncatedToolCallStillProducesValidJSON`), thinking block.
- [ ] Mọi test diabridge hiện có vẫn xanh không sửa.
- [ ] Comment ở `bridge.go:259` và `bridge.go:677` (khối `diaModels`) không còn nói Dia đi Bedrock; khớp `architecture.md` (Dia chỉ đi Vertex).

## Test first (write before implementing)
Thêm test đặc tả vào `bridge_test.go` cho từng nhánh liệt kê ở trên (chúng phải xanh ngay trên code cũ, vì đây là refactor giữ hành vi), rồi chạy `-count=3`; sau khi tách vẫn xanh. Một nhánh nào đỏ trên code cũ nghĩa là đã phát hiện bug: dừng và ghi lại.

## Files to touch
- be/internal/diabridge/bridge.go: tách `assembleSSE`, sửa comment
- be/internal/diabridge/bridge_test.go: test đặc tả

## Steps (thin end-to-end slice)
1. Viết test đặc tả, xác nhận xanh trên code cũ
2. Tách hàm, giữ chữ ký công khai
3. Chạy gate; đánh dấu `in-review` (KHÔNG `done`)
4. `/ccf:check` rồi `/ccf:updatespec` mới được đặt `done`

## Notes / best-practice sources
- Refactor và feature là hai task riêng (049 là feature phụ thuộc task này).
- Báo cáo slice 5: `assembleSSE` cyclomatic 29 (`bridge.go:332`), `messages` 19 (`bridge.go:205`).
- Đo lại sau khi tách (`gocyclo -over 0 ./internal/diabridge/`): `assembleSSE` 29 → 6; các bước mới `consume` 8, `contentItem` 9, `writeDelta` 4, `blockAt` 3, `content` 4, `message` 1, `openBlock` 2, `newSSEAssembly` 1. Không hàm nào của package vượt ngưỡng 30.
