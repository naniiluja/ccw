// User-visible text of the fallback tab.
export const fallbackStrings = {
  tab: 'Fallback',
  loading: 'Đang tải cấu hình fallback',
  loadError: 'Không tải được cấu hình fallback',
  intro:
    'Khi model nguồn lỗi, ccw thử lần lượt các đích theo thứ tự. Mỗi chuỗi tối đa 5 đích.',
  empty: 'Chưa có chuỗi fallback nào.',
  sourceLabel: 'Model nguồn',
  sourcePlaceholder: 'Tên model như request gọi',
  addSource: 'Thêm model',
  targetLabel: 'Đích mới',
  targetPlaceholder: 'nhà-cung-cấp/model',
  addTarget: 'Thêm đích',
  noTargets: 'Chưa có đích nào.',
  removeSource: (m: string) => `Xóa model ${m}`,
  up: (t: string) => `Đưa ${t} lên`,
  down: (t: string) => `Đưa ${t} xuống`,
  remove: (t: string) => `Xóa ${t}`,
  sourceInvalid: 'Nhập tên model, không có khoảng trắng',
  sourceDuplicate: 'Model này đã có chuỗi',
  tooManySources: 'Tối đa 100 model',
  targetInvalid: 'Nhập dạng nhà-cung-cấp/model',
  targetSelf: 'Đích không được trỏ về chính model nguồn',
  targetDuplicate: 'Đích này đã có trong chuỗi',
  targetTooMany: 'Mỗi chuỗi tối đa 5 đích',
  loop: 'Chuỗi fallback tạo thành vòng lặp',
  save: 'Lưu fallback',
  saved: 'Đã lưu cấu hình fallback.',
  rejected: 'Máy chủ từ chối cấu hình fallback. Kiểm tra lại từng model.',
  failed: 'Không lưu được cấu hình fallback. Thử lại sau.',
} as const

// User-visible text of the vision tab.
export const visionStrings = {
  tab: 'Vision',
  loading: 'Đang tải cấu hình vision',
  loadError: 'Không tải được cấu hình vision',
  intro:
    'Một model có vision mô tả ảnh thành chữ để model đích không có vision vẫn đọc được ảnh. Để trống model mô tả để tắt.',
  modelLabel: 'Model mô tả ảnh',
  modelHint: 'Dạng nhà-cung-cấp/model. Để trống để tắt.',
  modelPlaceholder: 'nhà-cung-cấp/model',
  modelInvalid: 'Nhập dạng nhà-cung-cấp/model',
  noVisionLabel: 'Model không có vision',
  noVisionHint: 'Mỗi dòng một model đích cần được mô tả ảnh, tối đa 100 dòng.',
  noVisionInvalid: 'Tối đa 100 model, không có khoảng trắng trong tên',
  limits: 'Giới hạn cố định trên máy chủ: tối đa 4 ảnh mỗi request, mỗi ảnh tối đa 4 MiB.',
  save: 'Lưu vision',
  saved: 'Đã lưu cấu hình vision.',
  rejected: 'Máy chủ từ chối cấu hình vision. Kiểm tra lại model.',
  failed: 'Không lưu được cấu hình vision. Thử lại sau.',
} as const

// User-visible text of the routing tab.
export const routingStrings = {
  tab: 'Định tuyến',
  loading: 'Đang tải cấu hình định tuyến',
  loadError: 'Không tải được cấu hình định tuyến',
  intro:
    'Chọn model xử lý từng lớp request. Để trống nếu không muốn ánh xạ lớp đó.',
  modelHint: 'Dạng nhà-cung-cấp/model, ví dụ groq/llama-3.3-70b-versatile.',
  modelPlaceholder: 'nhà-cung-cấp/model',
  empty: 'Để trống',
  searchPlaceholder: 'Tìm hoặc gõ nhà-cung-cấp/model',
  noMatch: 'Không có model khớp.',
  useTyped: (v: string) => `Dùng ${v}`,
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
    think: { label: 'Suy nghĩ', hint: 'Request đặt ngân sách suy nghĩ, hoặc effort từ high trở lên.' },
    longContext: { label: 'Ngữ cảnh dài', hint: 'Request vượt ngưỡng ngữ cảnh dài.' },
    webSearch: { label: 'Tìm web', hint: 'Request có tool tìm kiếm web.' },
    image: { label: 'Ảnh', hint: 'Request có ảnh đính kèm.' },
  },
} as const

// Label of the first tab of the providers page.
export const providersTab = 'Nhà cung cấp'
