# Task 057: Tab định tuyến trên dashboard

- **Vertical slice:** fe (api hook + trang con + test)
- **Depends on:** 056
- **Spec refs:** `frontend.md` (không chế component, tiếng Việt ở `strings.ts`, zod cho form có ràng buộc, hook ở `fe/src/api/`)
- **MCP to use:** shadcn (tra component có sẵn)
- **Gate (must be GREEN before the next slice):** `pnpm -C fe lint && pnpm -C fe typecheck && pnpm -C fe test && pnpm -C fe build` xanh
- **Touches UI:** yes
- **Runtime evidence:** bash scripts/ui-build.sh, built binary on 127.0.0.1:20190 with temp db -> GET /ui/providers 200, POST /login 302, GET /api/routing returned the default JSON with longContextThreshold 60000; not run: in-browser click-through of the Định tuyến tab (browser tools not used in this session), the tab behaviour is covered by routing-tab.test.tsx Browser part (task 064): `bash scripts/ui-build.sh` then `go run ./cmd/ccw -addr 127.0.0.1:20192 -db /tmp/ccw-064.db -dia-bridge-front ''` -> /ui/login 200. Real headless Chrome via rea capture_browser_scenario: form login -> /ui/providers -> tab Định tuyến -> open combobox Nền, typed groq/browser-test, chose the typed option, Lưu định tuyến -> goto /ui/providers again, tab Định tuyến, combobox Nền visible; sqlite3 settings row routing = {"background":"groq/browser-test",...,"longContextThreshold":60000} (persisted). Tab Fallback rendered (button Lưu fallback visible) and tab Vision clicked without error. No page errors; only a Chrome verbose console note about password form username field. Not exercised in the browser: editing or saving Fallback and Vision.
- **discipline:** off

## Goal (one sentence)
Admin xem và sửa cấu hình định tuyến theo lớp request ngay trên trang Providers, không cần gọi API tay.

## Acceptance criteria (verifiable)
- [ ] `fe/src/api/routing.ts`: kiểu `Routing`, `routingQuery`, `useRouting`, `useSetRouting` (theo `fe/src/api/providers.ts` rotation).
- [ ] `fe/src/pages/providers/routing-tab.tsx`: năm hàng (nền, suy nghĩ, ngữ cảnh dài, tìm web, ảnh) mỗi hàng chọn model từ danh sách model hiện có hoặc để trống, kèm trường ngưỡng ngữ cảnh dài; form kiểm bằng zod; lưu gọi `POST /api/routing`.
- [ ] Mọi chuỗi hiển thị bằng tiếng Việt ở `strings.ts` cạnh trang; không hiển thị lỗi thô của server.
- [ ] Chỉ ghép từ primitive trong `components/ui/`; nếu cần primitive mới thì `pnpm -C fe ui:add`.
- [ ] Test MSW: hiển thị cấu hình có sẵn, sửa một hàng, lưu gọi đúng body, lỗi hiển thị thông báo tiếng Việt.

## Test first (write before implementing)
`routing-tab.test.tsx` với MSW cho `GET` và `POST /api/routing`; đỏ trước khi có component.

## Files to touch
- fe/src/api/routing.ts (mới)
- fe/src/pages/providers/routing-tab.tsx (mới)
- fe/src/pages/providers/strings.ts
- fe/src/pages/providers/index.tsx: thêm tab
- fe/src/pages/providers/routing-tab.test.tsx (mới)

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài hook và tab
3. Gate xanh; kiểm bằng trình duyệt thật (bước tay) rồi ghi `Runtime evidence`; `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Danh sách ngoại lệ zod ở `frontend.md` không được nhân thêm; form này dùng zod (có ràng buộc ngưỡng).
