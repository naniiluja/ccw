# Task 064: Sửa các lỗi FE mà /ccf:check tìm ra

- **Vertical slice:** fe (tab Providers)
- **Depends on:** 057, 060
- **Spec refs:** `frontend.md` (không chế component, chuỗi hiển thị ở `strings.ts`, zod cho form có ràng buộc, hook ở `fe/src/api/`)
- **MCP to use:** shadcn (tra Command, Popover có sẵn)
- **Gate (must be GREEN before the next slice):** `pnpm -C fe lint && pnpm -C fe typecheck && pnpm -C fe test && pnpm -C fe build` xanh
- **Touches UI:** yes
- **Runtime evidence:** `bash scripts/ui-build.sh` then `go run ./cmd/ccw -addr 127.0.0.1:20192 -db /tmp/ccw-064.db -dia-bridge-front ''` -> /ui/login 200. Real headless Chrome via rea capture_browser_scenario: form login -> /ui/providers -> tab Định tuyến -> open combobox Nền, typed groq/browser-test, chose the typed option, Lưu định tuyến -> goto /ui/providers again, tab Định tuyến, combobox Nền visible; sqlite3 settings row routing = {"background":"groq/browser-test",...,"longContextThreshold":60000} (persisted). Tab Fallback rendered (button Lưu fallback visible) and tab Vision clicked without error. No page errors; only a Chrome verbose console note about password form username field. Not exercised in the browser: editing or saving Fallback and Vision.
- **discipline:** off

## Goal (one sentence)
Đóng ba `FAIL:` FE của `/ccf:check`: bộ chọn model cho tab Định tuyến, lỗi `hasLoop` ở tab Fallback, và nhãn tab nằm ngoài `strings.ts`.

## Acceptance criteria (verifiable)
- [ ] Tab Định tuyến (`routing-tab.tsx`): mỗi hàng chọn model từ danh sách model đã có hoặc để trống, dùng hook `useModelIds` (`fe/src/api/keys.ts`) và các primitive `command` và `popover` có sẵn trong `fe/src/components/ui/` (không viết primitive mới; nếu thiếu thì `pnpm -C fe ui:add`). Người dùng vẫn gõ được một giá trị `provider/model` không nằm trong danh sách (model của provider chưa tải) và vẫn bị zod kiểm dạng. Có lựa chọn "để trống". Các test của tab hiện có giữ nguyên ý nghĩa.
- [ ] Tab Fallback (`fallback-tab.tsx`): `hasLoop` chỉ xét cạnh MỚI thêm, không quét cả bản đồ. Cấu hình đã lưu có sẵn cặp A sang B, B sang A (server nhận cặp này, xem `be/internal/httpapi/fallback_test.go:102`) không còn chặn việc thêm đích vào chuỗi khác. Thêm đích tạo vòng với chính chuỗi đang sửa vẫn bị từ chối. Test: cấu hình lưu sẵn cặp hai chiều, thêm `gpt-5` sang `cerebras/x` thành công; thêm cạnh khép vòng vẫn bị từ chối.
- [ ] Nhãn tab `Nhà cung cấp` (`fe/src/pages/providers/index.tsx:39`) lấy từ `strings.ts` (ví dụ khóa `providersTab`), không viết thẳng trong JSX.
- [ ] `.claude/rules/frontend.md`: danh sách form dùng zod thêm `providers/routing-tab.tsx`, `providers/fallback-tab.tsx`, `providers/vision-tab.tsx`.
- [ ] Runtime evidence thật: chạy binary nhúng UI trên một DB tạm và bấm thử ba tab trong trình duyệt thật (xem Notes); ghi kết quả vào `Runtime evidence` của chính task này, và của 057 và 060 nếu thực hiện được.

## Test first (write before implementing)
`fallback-tab.test.tsx`: ca cấu hình lưu sẵn cặp hai chiều, thêm đích vào chuỗi khác phải thành công (đỏ trước khi sửa). `routing-tab.test.tsx`: chọn một model từ danh sách (MSW trả danh sách cho `useModelIds`), chọn "để trống", gõ một giá trị ngoài danh sách. Đỏ trước khi cài.

## Files to touch
- fe/src/pages/providers/routing-tab.tsx
- fe/src/pages/providers/routing-tab.test.tsx
- fe/src/pages/providers/fallback-tab.tsx
- fe/src/pages/providers/fallback-tab.test.tsx
- fe/src/pages/providers/strings.ts
- fe/src/pages/providers/index.tsx
- fe/src/api/routing.ts
- .claude/rules/frontend.md
- .claude/plan/task-057-routing-tab-fe.md
- .claude/plan/task-060-fallback-vision-tab-fe.md

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài tối thiểu
3. Gate xanh, kiểm trình duyệt thật, rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Trình duyệt thật: nếu có công cụ trình duyệt thì dùng (mcp `claude-in-chrome`, hoặc `capture_browser_scenario` của rea với `executable_path` là Chrome ở `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome` và `start_url` trỏ vào `http://127.0.0.1:<cổng>/ui/providers` của binary tạm, đăng nhập bằng mật khẩu đặt qua `CCW_PASSWORD`). Nếu không có công cụ nào, ghi nguyên văn `not run: <lý do>` và nói rõ trong báo cáo.
