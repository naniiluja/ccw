# Pending — ccw

> One table for what is still waiting after a task closes: residual risks a task was `accepted` with, and actions only a human can take. It is never archived, so a row outlives the iteration that created it.
> `Kind`: `risk` (a behavior not yet observed or a known gap the owner accepted) or `action` (a step waiting on a human, e.g. a paid run or a manual check). `Status`: `open` or `closed`, written as a bare word.
> Close a row only when its `Closing evidence` exists (a captured payload, a run log, a commit), and write that evidence into the cell. The session-start hook reminds the first 5 `open` rows every session.
> `/ccf:updatespec` writes a `risk` row before it marks a task `accepted`, and closes an `action` row once its closing evidence exists.

| ID | Kind | Task | What | Who | Closing evidence | Status |
|---|---|---|---|---|---|---|
| R1 | risk | 057 | Tab Định tuyến: phần trình duyệt thật chỉ có một lần lưu rồi tải lại (064); phần còn lại dựa vào test MSW | owner | một lần bấm thử các hàng khác của tab trên binary nhúng UI | open |
| R2 | risk | 060 | Tab Fallback và Vision: sửa và lưu chưa từng thử trong trình duyệt thật, chỉ có test MSW và lệnh curl vào `/api/fallback`, `/api/vision` | owner | ảnh chụp hoặc log trình duyệt thật khi thêm, đổi chỗ, xóa một đích fallback và lưu cấu hình vision rồi tải lại | open |
| R3 | risk | 064 | Cùng khoảng trống với R2: bằng chứng trình duyệt của 064 chỉ phủ tab Định tuyến, tab Fallback và Vision chỉ được mở ra | owner | giống R2 | open |
| A4 | action | 062 | Đo cache hit của Dia sau khi build lại ccw: chạy một phiên Claude Code qua provider `dia`, tính `cache_read / (input + cache_creation + cache_read)` từ `usage` trong bản ghi phiên, và đọc log `diabridge.cache.prefix` (`first_diff`, `attribution_sha`, `ttl_1h_points`). Trước sửa là 18.0 phần trăm (cache_read 0.81M trên 4.50M) | owner | tỉ lệ đo được và dòng log `first_diff` của hai request liên tiếp | open |
