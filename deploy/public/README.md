# VPS Control

Biến một máy Windows thành nơi chạy VPS Linux có dashboard riêng. Mở **PowerShell** và dán:

```powershell
irm https://raw.githubusercontent.com/nhatprx/vps-setup/main/cai.ps1 | iex
```

Nếu dòng trên không tải được vì kho này đang để riêng tư: tải `vps-setup.exe` ở mục *Releases* rồi bấm đúp.

Bấm **Yes** khi Windows hỏi quyền, rồi đặt mật khẩu cho dashboard. Windows khởi động lại một lần để bật Hyper-V, sau khi đăng nhập thì bộ cài tự chạy tiếp. Chạy lại dòng này khi đã cài xong sẽ cập nhật các chương trình trên Windows.

**Cần có:** Windows 10 hoặc 11 bản Pro 64-bit, ảo hóa bật trong BIOS, 8 GB RAM, trống 60 GB ở ổ đĩa Windows, máy cắm dây mạng.

**Bộ cài làm gì:** bật Hyper-V, tải Ubuntu từ ubuntu.com, tạo máy ảo `vps`, nối nó vào mạng nhà, cài dashboard bên trong, cài `vps-agent` và `vps-connect` trên Windows, tắt chế độ tự ngủ khi cắm điện.

Khóa và mật khẩu được tạo trên máy của bạn. Kho này không chứa khóa hay mật khẩu nào.

Chỉ thử, không đụng tới VPS chính: đặt `$env:VPS_SETUP='-name vps-test'` trước khi chạy dòng trên.
