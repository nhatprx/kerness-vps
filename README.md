# VPS Control

Dashboard quản lý một máy ảo Linux chạy trong Hyper-V.

- **Từ Hyper-V:** bật, tắt, khởi động lại, ngắt nguồn, checkpoint, đổi vCPU/RAM
- **Từ bên trong VPS (SSH):** số liệu trực tiếp, terminal, Docker, dịch vụ systemd, log
- **Giám sát:** lịch sử 7 ngày, theo dõi web, cảnh báo Telegram, nhật ký thao tác

Xem thử với dữ liệu giả lập: `npm install && npm run build && npm run demo`, mở http://localhost:8788, mật khẩu `demo`.

## Dùng trên máy này

Bấm đúp `start.cmd` và đồng ý khi Windows hỏi quyền admin (Hyper-V cần quyền này). Lần đầu, cửa sổ sẽ hỏi tên VM, user của VPS và mật khẩu dashboard, rồi in ra một dòng lệnh để dán vào VPS. Sau đó dashboard mở tại http://localhost:8787.

Giữ cửa sổ đó mở khi dùng. Đóng cửa sổ là tắt dashboard, VPS vẫn chạy bình thường.

Dòng lệnh dán vào VPS cho SSH key `data/ssh_key` quyền tương đương root trên VPS, nên hãy giữ kỹ thư mục `data/`.

## Tùy chọn

- **Chạy nền cùng Windows:** mở PowerShell bằng quyền admin, chạy `powershell -ExecutionPolicy Bypass -File scripts\install-autostart.ps1`. Script thêm user của bạn vào nhóm *Hyper-V Administrators*. Gỡ tác vụ bằng `-Uninstall`.
- **Mở từ thiết bị khác:** `tailscale serve --bg 8787`. Không dùng `tailscale funnel` vì lệnh đó đưa dashboard ra internet.

## Vận hành

| Việc | Cách làm |
|---|---|
| Đổi mật khẩu, VM hoặc SSH | `npm run setup`, rồi mở lại dashboard |
| Khởi động lại dashboard | Đóng cửa sổ, chạy lại `start.cmd` (nếu chạy nền: khởi động lại tác vụ `VPS Control`) |
| Xem lỗi | `data/server.log` |
| Cập nhật sau khi sửa code | `npm run build`, rồi mở lại dashboard |
| Kiểm tra code | `npm run check` và `npm test` |

`data/` chứa cấu hình, hash mật khẩu, token Telegram, SSH key và lịch sử. Không đưa thư mục này lên git.

## Giới hạn

- Checkpoint nằm cùng ổ đĩa với VPS và không thay thế được backup.
- Cảnh báo gửi từ chính máy này. Muốn biết khi cả máy mất kết nối, cần thêm một dịch vụ giám sát bên ngoài.
