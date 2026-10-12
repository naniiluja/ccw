# Task 060: Tab fallback và vision trên dashboard

- **Vertical slice:** fe (api hook + trang con + test)
- **Depends on:** 057, 059
- **Spec refs:** `frontend.md`
- **MCP to use:** shadcn
- **Gate (must be GREEN before the next slice):** `pnpm -C fe lint && pnpm -C fe typecheck && pnpm -C fe test && pnpm -C fe build` xanh
- **Touches UI:** yes
- **Runtime evidence:** `bash scripts/ui-build.sh` then binary on 127.0.0.1:20191 with temp DB, POST /login (form) -> 302; GET /api/fallback -> `{}`, GET /api/vision -> `{"model":"","noVision":[]}`; POST /api/fallback `{"gpt-5":["groq/a"]}` -> 200 and read back identical; POST /api/vision `{"model":"","noVision":["m1"]}` -> 200 and read back identical; GET /ui/providers -> 200. Browser click-through: not run: no browser tool loaded in this session (MSW tests cover the UI behaviour). Server stopped. Browser part (task 064): `bash scripts/ui-build.sh` then `go run ./cmd/ccw -addr 127.0.0.1:20192 -db /tmp/ccw-064.db -dia-bridge-front ''` -> /ui/login 200. Real headless Chrome via rea capture_browser_scenario: form login -> /ui/providers -> tab Định tuyến -> open combobox Nền, typed groq/browser-test, chose the typed option, Lưu định tuyến -> goto /ui/providers again, tab Định tuyến, combobox Nền visible; sqlite3 settings row routing = {"background":"groq/browser-test",...,"longContextThreshold":60000} (persisted). Tab Fallback rendered (button Lưu fallback visible) and tab Vision clicked without error. No page errors; only a Chrome verbose console note about password form username field. Not exercised in the browser: editing or saving Fallback and Vision.
- **discipline:** off

## Goal (one sentence)
Admin sửa chuỗi fallback theo model và cấu hình vision fusion ngay trên dashboard.

## Acceptance criteria (verifiable)
- [ ] `fe/src/api/routing.ts` thêm hook cho `/api/fallback` và `/api/vision`.
- [ ] Tab fallback: danh sách model nguồn, mỗi model có chuỗi đích sắp thứ tự được (thêm, xóa, đổi chỗ), chặn vòng lặp ngay ở form bằng zod.
- [ ] Tab vision: chọn model mô tả và bật cho các model đích; hiển thị giới hạn ảnh.
- [ ] Chuỗi tiếng Việt ở `strings.ts`, lỗi hiển thị bằng thông báo tiếng Việt, test MSW cho từng tab.

## Test first (write before implementing)
Hai tệp test MSW cho tab fallback và tab vision; đỏ trước khi có component.

## Files to touch
- fe/src/api/routing.ts
- fe/src/pages/providers/fallback-tab.tsx (mới)
- fe/src/pages/providers/vision-tab.tsx (mới)
- fe/src/pages/providers/strings.ts
- fe/src/pages/providers/index.tsx
- fe/src/pages/providers/fallback-tab.test.tsx (mới)
- fe/src/pages/providers/vision-tab.test.tsx (mới)

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài
3. Gate xanh; kiểm trình duyệt thật rồi ghi `Runtime evidence`; `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Test FE `keys.test.tsx` và `drift.test.tsx` đôi khi đỏ chập chờn: chạy lại một lần trước khi kết luận.
