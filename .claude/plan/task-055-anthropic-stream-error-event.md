# Task 055: Stream cụt báo bằng event error cho caller Anthropic

- **Vertical slice:** httpapi (relay stream)
- **Depends on:** 054
- **Spec refs:** `error-handling.md` (envelope theo shape caller), `logging.md` (`proxy.stream.cut`). Anthropic: https://platform.claude.com/docs/en/build-with-claude/streaming (event `error`); Claude Code: stream kết thúc sạch trước `message_delta` được coi là kết nối rơi
- **MCP to use:** gopls
- **Gate (must be GREEN before the next slice):** `cd be && go test -race ./internal/httpapi/ -run 'Proxy|Stream|Failover'` xanh; `bash scripts/check.sh` xanh
- **Touches UI:** no
- **Runtime evidence:**
- **discipline:** off

## Goal (one sentence)
Khi upstream đứt giữa stream, caller dùng shape Anthropic nhận một `event: error` đúng shape thay vì một stream ngắn mang status 200 không dấu hiệu.

## Acceptance criteria (verifiable)
- [ ] `streamBody` (`be/internal/httpapi/proxy.go`) khi đọc lỗi không phải EOF và caller là Anthropic (path `/v1/messages`), ghi `event: error` với `{"type":"error","error":{"type":"api_error"|"overloaded_error","message":...}}` rồi flush; vẫn log `proxy.stream.cut`.
- [ ] Caller OpenAI không đổi hành vi.
- [ ] Khi relay phản hồi lỗi upstream, `x-should-retry` và `retry-after` được giữ nguyên (nếu chưa).
- [ ] `TestFailoverStreamCutMidway` và `TestProxyStreamsWithoutBuffering` vẫn xanh.

## Test first (write before implementing)
Thêm test với upstream giả cắt kết nối sau vài byte, hai biến thể caller Anthropic và OpenAI; biến thể Anthropic đỏ trước khi cài.

## Files to touch
- be/internal/httpapi/proxy.go
- be/internal/httpapi/proxy_test.go

## Steps (thin end-to-end slice)
1. Viết test, xác nhận đỏ
2. Cài tối thiểu trong `streamBody`
3. Gate xanh rồi `in-review`
4. `/ccf:check` rồi `/ccf:updatespec`

## Notes / best-practice sources
- Task này chạm `proxy.go` nên phải chờ 054 (cùng file).
