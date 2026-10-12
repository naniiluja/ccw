// User-visible text of the routing tab.
export const routingStrings = {
  tab: 'Định tuyến',
  loading: 'Đang tải cấu hình định tuyến',
  loadError: 'Không tải được cấu hình định tuyến',
  intro:
    'Chọn model xử lý từng lớp request. Để trống nếu không muốn ánh xạ lớp đó.',
  modelHint: 'Dạng nhà-cung-cấp/model, ví dụ groq/llama-3.3-70b-versatile.',
  modelPlaceholder: 'nhà-cung-cấp/model',
  modelInvalid: 'Nhập dạng nhà-cung-cấp/model',
  thresholdLabel: 'Ngưỡng ngữ cảnh dài',
  thresholdHint: 'Request dài hơn ngưỡng này (đơn vị token) được xếp vào lớp ngữ cảnh dài.',
  thresholdInvalid: 'Nhập số nguyên dương',
  save: 'Lưu định tuyến',
  saved: 'Đã lưu cấu hình định tuyến.',
  rejected: 'Máy chủ từ chối cấu hình định tuyến. Kiểm tra lại từng model.',
  failed: 'Không lưu được cấu hình định tuyến. Thử lại sau.',
  rows: {
    background: { label: 'Nền', hint: 'Việc nền như đặt tên hội thoại, tóm tắt.' },
    think: { label: 'Suy nghĩ', hint: 'Request bật chế độ suy nghĩ.' },
    longContext: { label: 'Ngữ cảnh dài', hint: 'Request vượt ngưỡng ngữ cảnh dài.' },
    webSearch: { label: 'Tìm web', hint: 'Request có tool tìm kiếm web.' },
    image: { label: 'Ảnh', hint: 'Request có ảnh đính kèm.' },
  },
} as const
