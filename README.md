# VPS Control

Dashboard quản lý một VPS Linux, chạy ngay trong VPS đó. Mỗi dự án của bạn là một máy Linux nhỏ, có CPU, RAM, ổ đĩa và mạng riêng. Không cần tài khoản hay dịch vụ nào khác.

```
Mac, Windows: vps-connect ── WireGuard, cổng UDP 51820 ──> VPS: vps-control ──> project (Incus)
              http://localhost:8787                             │
Windows chứa VPS: vps-agent ── WireGuard ───────────────────────┘  đổi CPU, RAM của VPS
```

| Chương trình | Chạy ở đâu | Để làm gì |
|---|---|---|
| `vps-control` | VPS | Dashboard, có sẵn WireGuard bên trong |
| `vps-connect` | Mac, Windows, Linux | Mở dashboard bằng file khóa của thiết bị |
| `vps-setup` | Máy Windows | Bộ cài: tạo VPS và cài hai chương trình còn lại trên Windows |
| `vps-agent` | Máy Windows chứa VPS | Gửi CPU, RAM, ổ đĩa, nhiệt độ của máy Windows; đổi vCPU và RAM của VPS qua Hyper-V |

Dashboard làm được: tạo và quản lý project, đổi tài nguyên của VPS, xem số liệu và lịch sử 7 ngày, terminal, Docker, dịch vụ hệ thống, theo dõi web, cảnh báo Telegram, quản lý thiết bị, nhật ký thao tác.

## Cài đặt

Trên máy Windows, mở **PowerShell** và dán:

```powershell
irm https://raw.githubusercontent.com/nhatprx/vps-setup/main/cai.ps1 | iex
```

Bấm **Yes** khi Windows hỏi quyền, đặt mật khẩu dashboard. Windows khởi động lại một lần để bật Hyper-V, sau khi đăng nhập thì bộ cài tự chạy tiếp và mở dashboard khi xong.

**Cần có:** Windows 10 hoặc 11 bản Pro 64-bit, ảo hóa bật trong BIOS, 8 GB RAM, trống 60 GB ở ổ đĩa Windows, máy cắm dây mạng.

Bộ cài tải từ kho [vps-setup](https://github.com/nhatprx/vps-setup), nên kho đó phải công khai lúc cài. Trong đó không có khóa hay mật khẩu nào, tất cả được tạo trên máy của bạn.

| Muốn | Cách làm |
|---|---|
| Cập nhật chương trình trên Windows | Chạy lại đúng dòng trên |
| Thử bộ cài mà không đụng VPS chính | Chạy `$env:VPS_SETUP='-name vps-test'` trước, rồi chạy dòng trên |
| Xóa một VPS và toàn bộ dữ liệu của nó | Chạy `$env:VPS_SETUP='-remove -name vps-test'` trước, rồi chạy dòng trên |

### Thêm máy Mac

1. Dashboard trên Windows, trang *Thiết bị*, *Thêm thiết bị*, tải file khóa và chép sang Mac.
2. Trên Mac, trong thư mục project này (cần Go 1.27):

```sh
mkdir -p bin && go build -o bin/vps-connect ./cmd/vps-connect
bin/vps-connect install FILE_KHÓA.conf
```

Từ đó chỉ cần mở http://localhost:8787. Gỡ bằng `bin/vps-connect uninstall`.

### Vào từ ngoài

1. Nhà mạng phải cấp IP public. Nếu IP của modem bắt đầu bằng `100.64` đến `100.127` thì đó là IP dùng chung, hãy gọi nhà mạng.
2. Trên modem: giữ cố định IP cho VPS, và chuyển cổng **UDP 51820** tới IP đó. VPS luôn dùng MAC `00:15:5D:01:04:01`, nên cài lại không phải chỉnh modem.
3. Trên dashboard, trang *Thiết bị*: bật *Tự cập nhật IP* với một tên miền ở Cloudflare, hoặc nhập IP ở *Địa chỉ VPS*.

## Sử dụng

**Tài nguyên của VPS** nằm ở trang *Máy chủ*. VPS dùng ít thì trả RAM lại cho Windows, cần nhiều thì tăng dần tới mức tối đa. Nới rộng khoảng RAM có tác dụng ngay. Đổi số vCPU hoặc thu hẹp khoảng RAM thì VPS phải tắt rồi bật lại, dashboard sẽ hỏi trước.

**Project:**

- CPU, RAM, ổ đĩa đổi được ngay khi project đang chạy. Ổ đĩa không giảm xuống dưới mức đang dùng.
- Project ra được internet nhưng không tới được project khác, VPS, container Docker của VPS hay mạng trong nhà. Bên ngoài chỉ vào được những cổng bạn gắn tên miền.
- Docker chạy được bên trong project.
- Project mới tải hệ điều hành từ images.linuxcontainers.org.
- Xóa project là xóa hết dữ liệu của nó. Dashboard không tự sao lưu.

**Đưa web ra internet:** trang *Project*, menu *Domains* của project. Nhập tên miền và cổng mà app đang nghe, ví dụ `shop.example.com` và `3000`. Khách vào bằng HTTPS, modem không phải mở cổng nào.

- Tên miền chính phải đang dùng Cloudflare. HTTPS miễn phí chỉ có cho `example.com` và tên một cấp như `shop.example.com`.
- Lần đầu cần một API token của Cloudflare (*My Profile*, *API Tokens*, *Create Custom Token*) với ba quyền: `Account, Cloudflare Tunnel, Edit`, `Zone, Zone, Read` và `Zone, DNS, Edit`. Chỉ chọn đúng tài khoản và tên miền cần dùng.
- Tên đang dùng cho việc khác thì bị từ chối, không bao giờ bị ghi đè.
- App nghe HTTP ở `127.0.0.1` hoặc `0.0.0.0` trong project đều được. App thấy khách đến từ `127.0.0.1`; IP thật nằm trong header `CF-Connecting-IP`.
- Project tắt thì khách thấy trang lỗi của Cloudflare. Xóa project thì tên miền của nó cũng được gỡ.

**Thêm thiết bị** ở trang *Thiết bị*. Mỗi file khóa chỉ tải được một lần. File đúng chuẩn WireGuard, nên điện thoại có thể dùng ứng dụng WireGuard chính thức rồi mở `http://10.213.77.1`.

## Vận hành

Các lệnh có `sudo` chạy trên VPS.

| Việc | Cách làm |
|---|---|
| Cập nhật dashboard sau khi sửa code | Trên Mac: `deploy/deploy.sh vps@vps`. Cần Go 1.27, Node.js 22.18 trở lên và SSH vào VPS (xem dưới). Mật khẩu và dữ liệu được giữ nguyên |
| Phát hành bộ cài mới | Trên Mac: `deploy/release.sh --publish` |
| Đổi khóa của agent | Trang *Máy chủ*: tạo file khóa mới, chép `vps-agent.exe` từ `C:\Program Files\VPS Agent` ra cạnh file đó rồi mở |
| Xem log dashboard | `sudo journalctl -u vps-control -n 50` (thêm `-f` để xem liên tục) |
| Xem log agent | `C:\Program Files\VPS Agent\agent.log`, cần quyền quản trị viên |
| Xem log cài đặt lần đầu | `/var/log/vps-setup.log` |

**Đổi địa chỉ gọi tới VPS:** trang *Thiết bị*, nút *Địa chỉ VPS*. Nhập được nhiều địa chỉ, thiết bị thử lần lượt. Địa chỉ của VPS trong mạng nhà được tự thêm vào. Các máy dùng `vps-connect` và agent tự nhận danh sách mới ở lần kết nối sau, nên hãy thêm địa chỉ mới trước khi bỏ địa chỉ cũ. Ứng dụng WireGuard chính thức thì phải sửa dòng `Endpoint` bằng tay.

**Khi nhà mạng đổi IP:** trang *Thiết bị*, nút *Tự cập nhật IP*. Cần một tên miền đang dùng Cloudflare và một API token có quyền `Zone:Read` và `DNS:Edit` cho tên miền đó. VPS xem IP của mình mỗi 2 phút, và ghi IP mới vào tên bạn chọn. Nó từ chối tên đang dùng cho việc khác. Ai biết tên này cũng xem được IP nhà bạn, nhưng không vào được VPS nếu thiếu khóa.

**SSH không cần mở cổng:** khi `vps-connect` đang chạy, SSH của VPS nằm ở `127.0.0.1` cổng `8722`. VPS chỉ nhận khóa SSH, không nhận mật khẩu, và lúc mới cài thì chưa có khóa nào. Mở *Terminal* trên dashboard và thêm khóa công khai của Mac vào `~/.ssh/authorized_keys`. Mẫu cho `~/.ssh/config`, ưu tiên đi thẳng khi ở nhà:

```
Match host vps exec "nc -z -G 1 192.168.1.8 22 2>/dev/null"
  HostName 192.168.1.8
  Port 22

Host vps
  HostName 127.0.0.1
  Port 8722
  HostKeyAlias vps
  User vps
```

**Đổi mật khẩu:** vào VPS bằng SSH với đúng user đã dùng khi cài. Không dùng terminal trong dashboard, vì nó đóng ngay khi dịch vụ dừng.

```sh
sudo systemctl stop vps-control
vps-control setup
sudo systemctl start vps-control
```

Dữ liệu nằm trong `/var/lib/vps-control`: hash mật khẩu, khóa WireGuard, token Telegram và Cloudflare, lịch sử. Không chia sẻ thư mục này.

### Gỡ cài đặt

Xóa VPS cùng toàn bộ dữ liệu: xem bảng ở phần Cài đặt, với tên `vps`. Gỡ agent, trong PowerShell quyền quản trị viên: `& "C:\Program Files\VPS Agent\vps-agent.exe" -uninstall`. Gỡ kết nối: `& "$env:APPDATA\VPS Control\vps-connect.exe" uninstall`.

## Bảo mật

- **Hai lớp kiểm tra:** phải có file khóa của thiết bị, sau đó phải nhập mật khẩu. Sai mật khẩu 5 lần thì khóa đăng nhập 1 phút.
- **Chỉ mở một cổng UDP.** WireGuard không trả lời gói tin không có khóa đúng. Trang web không nghe trên cổng nào của VPS, nên app và container trên VPS cũng không gọi tới được.
- **Agent không mở cổng nào trên Windows.** Khóa của nó chỉ dùng được cho việc của agent, không vào được dashboard. Nó chỉ gửi số liệu của máy, và đổi tài nguyên của đúng một máy ảo trong trần đặt trên Windows. Dù VPS bị chiếm quyền cũng không vượt được trần đó.
- **File khóa giống chìa khóa nhà:** không gửi qua chat hay đưa lên git. Mất thiết bị thì xóa nó ở trang *Thiết bị*, khóa mất hiệu lực ngay.
- **Web của project đi qua Cloudflare Tunnel.** `cloudflared` chỉ gọi ra ngoài, chạy bằng user riêng không có quyền gì, và không tới được VPS hay mạng trong nhà. Nó vào project qua một file socket cho từng cổng, nên tường lửa của project vẫn đóng. Ai chiếm được tài khoản Cloudflare của bạn thì đổi được web mà khách thấy, nhưng không vào được mạng nhà.
- **Vào được dashboard gần như có quyền root:** user `vps` chạy dashboard dùng được `sudo` không cần mật khẩu, và nằm trong nhóm `incus-admin` và `docker`. Hãy dùng mật khẩu mạnh.
- **Project dùng chung nhân Linux với VPS.** Root trong project không phải root của VPS, nhưng ngăn cách này yếu hơn máy ảo thật. Không cho người lạ chạy code trong project.
- Lỗ hổng trong thư viện chỉ được vá khi bạn cập nhật: `go get -u ./... && go mod tidy`, chạy test rồi cài lại. Riêng `cloudflared` thì đổi phiên bản và mã SHA-256 trong `deploy/install.sh`.

## Giới hạn

- Không bật lại được VPS đã tắt. Hãy bật từ Hyper-V.
- Nhiệt độ là của cảm biến trên bo mạch chủ, vì Windows không tự đọc được cảm biến trong lõi CPU. Nhiều máy bàn không có cảm biến này, khi đó dashboard hiện "–".
- Không cảnh báo được khi chính VPS tắt hoặc mất mạng.

## Phát triển

```sh
npm ci
npm run build     # build giao diện; cần chạy trước các lệnh Go vì Go nhúng web/dist
npm run check     # kiểm tra kiểu TypeScript
go test ./...
```

| Thư mục | Nội dung |
|---|---|
| `cmd/` | Các chương trình ở bảng trên |
| `internal/server` | API cho giao diện |
| `internal/project` | Project, qua API của Incus |
| `internal/host`, `internal/agent` | Hai đầu của đường nói chuyện với máy Windows |
| `internal/setup` | Phần của bộ cài không cần Windows: ổ đĩa, đĩa cấu hình, lần khởi động đầu của VPS |
| `internal/tunnel` | WireGuard và danh sách thiết bị |
| `internal/domains` | Tên miền của project, qua Cloudflare Tunnel |
| `internal/cloudflare` | Phần API của Cloudflare dùng chung |
| `internal/dyndns` | Ghi IP mới vào tên miền trên Cloudflare |
| `internal/system`, `internal/monitor`, `internal/store` | Đọc và điều khiển Linux, cảnh báo, SQLite |
| `web/` | Giao diện React |
| `deploy/` | Cập nhật VPS, phát hành bộ cài. `deploy/public` là nội dung của kho công khai |

Test của các script Hyper-V chạy PowerShell thật với một Hyper-V giả lập, và tự bỏ qua nếu máy không có `pwsh`.

Chạy ngay trên Mac (số liệu và project sẽ báo lỗi vì cần Linux):

```sh
go build -o bin/vps-control ./cmd/vps-control
bin/vps-control -data bin/data setup     # nhập địa chỉ 127.0.0.1
bin/vps-control -data bin/data serve
go run ./cmd/vps-connect bin/data/first-device.conf   # ở cửa sổ khác
```
