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

Dashboard làm được: tạo và quản lý project, sao lưu tự động, kho file S3 riêng, dùng chung tài khoản Claude và Codex qua Agent Pool, đổi tài nguyên của VPS, xem số liệu và lịch sử 7 ngày, terminal, Docker, dịch vụ hệ thống, theo dõi web, cảnh báo Telegram, tài khoản cho người khác trong nhóm, quản lý thiết bị, nhật ký thao tác.

## Cài đặt

Trên máy Windows, mở **PowerShell** và dán:

```powershell
irm https://raw.githubusercontent.com/nhatprx/vps-setup/main/cai.ps1 | iex
```

Khi kho [vps-setup](https://github.com/nhatprx/vps-setup) đang để riêng tư thì dòng trên không tải được. Hãy đăng nhập GitHub trong trình duyệt, tải `vps-setup.exe` ở [trang phát hành](https://github.com/nhatprx/vps-setup/releases) rồi bấm đúp. Nếu Windows báo chương trình lạ, chọn *More info*, *Run anyway*.

Bấm **Yes** khi Windows hỏi quyền. Bộ cài (tiếng Anh) hỏi tên máy chủ, ổ đĩa để cài, mật khẩu dashboard và mật khẩu root. Mật khẩu root chỉ dùng ở cửa sổ của máy ảo trong Hyper-V Manager, khi dashboard hỏng: SSH chỉ nhận khóa. Windows khởi động lại một lần để bật Hyper-V, sau khi đăng nhập thì bộ cài tự chạy tiếp và mở dashboard khi xong.

**Cần có:** Windows 10 hoặc 11 bản Pro 64-bit, ảo hóa bật trong BIOS, 8 GB RAM, một ổ gắn trong còn trống 60 GB, máy cắm dây mạng.

Trong bộ cài và kho đó không có khóa hay mật khẩu nào, tất cả được tạo trên máy của bạn.

| Muốn | Cách làm |
|---|---|
| Cập nhật chương trình trên Windows | Chạy lại đúng dòng trên, hoặc tải và mở `vps-setup.exe` mới, chọn *Update* |
| Gỡ sạch VPS khỏi máy | Windows *Settings*, *Apps*, *VPS Control*, *Uninstall*; hoặc mở `vps-setup.exe`, chọn *Remove* |
| Thử bộ cài mà không đụng VPS chính | Chạy `$env:VPS_SETUP='-name vps-test'` trước, rồi chạy dòng trên |
| Xóa một VPS thử và toàn bộ dữ liệu của nó | Chạy `$env:VPS_SETUP='-remove -name vps-test'` trước, rồi chạy dòng trên |

### Thêm máy Mac

1. Dashboard trên Windows, trang *Devices*, *Add device*, tải file khóa và chép sang Mac.
2. Trên Mac, trong thư mục project này (cần Go 1.27):

```sh
mkdir -p bin && go build -o bin/vps-connect ./cmd/vps-connect
bin/vps-connect install FILE_KHÓA.conf
```

Từ đó chỉ cần mở http://localhost:8787. Gỡ bằng `bin/vps-connect uninstall`.

### Vào từ ngoài

1. Nhà mạng phải cấp IP public. Nếu IP của modem bắt đầu bằng `100.64` đến `100.127` thì đó là IP dùng chung, hãy gọi nhà mạng.
2. Trên modem: giữ cố định IP cho VPS, và chuyển cổng **UDP 51820** tới IP đó. VPS luôn dùng MAC `00:15:5D:01:04:01`, nên cài lại không phải chỉnh modem.
3. Trên dashboard, trang *Devices*: bật *Auto-update IP* với một tên miền ở Cloudflare, hoặc nhập IP ở *VPS address*.

## Sử dụng

**Tài nguyên của VPS** nằm ở trang *Host*. VPS dùng ít thì trả RAM lại cho Windows, cần nhiều thì tăng dần tới mức tối đa. Nới rộng khoảng RAM có tác dụng ngay. Đổi số vCPU hoặc thu hẹp khoảng RAM thì VPS phải tắt rồi bật lại, dashboard sẽ hỏi trước.

**Project:**

- CPU, RAM, ổ đĩa đổi được ngay khi project đang chạy. Ổ đĩa không giảm xuống dưới mức đang dùng.
- Project ra được internet nhưng không tới được project khác, VPS, container Docker của VPS hay mạng trong nhà. Bên ngoài chỉ vào được những cổng bạn gắn tên miền.
- Docker chạy được bên trong project.
- Project mới tải hệ điều hành từ images.linuxcontainers.org.
- Xóa project là xóa hết dữ liệu và mọi snapshot của nó. Bản sao ngoài VPS thì vẫn còn, xem *Sao lưu*.

**Đưa web ra internet:** trang *Projects*, menu *Domains* của project. Nhập tên miền và cổng mà app đang nghe, ví dụ `shop.example.com` và `3000`. Khách vào bằng HTTPS, modem không phải mở cổng nào.

- Tên miền chính phải đang dùng Cloudflare. HTTPS miễn phí chỉ có cho `example.com` và tên một cấp như `shop.example.com`.
- Lần đầu cần một API token của Cloudflare (*My Profile*, *API Tokens*, *Create Custom Token*) với ba quyền: `Account, Cloudflare Tunnel, Edit`, `Zone, Zone, Read` và `Zone, DNS, Edit`. Chỉ chọn đúng tài khoản và tên miền cần dùng.
- Tên đang dùng cho việc khác thì bị từ chối, không bao giờ bị ghi đè.
- App nghe HTTP ở `127.0.0.1` hoặc `0.0.0.0` trong project đều được. App thấy khách đến từ `127.0.0.1`; IP thật nằm trong header `CF-Connecting-IP`.
- Project tắt thì khách thấy trang lỗi của Cloudflare. Xóa project thì tên miền của nó cũng được gỡ.

**Kho file (S3):** trang *Storage*. App trong project cất ảnh, tài liệu vào đó bằng thư viện S3 bất kỳ, giống Amazon S3.

1. *Create bucket*: mỗi app một bucket, kèm giới hạn dung lượng.
2. Tab *Keys*, *Create key*: chọn quyền chỉ đọc hoặc đọc và ghi cho từng bucket. Khóa bí mật chỉ hiện một lần, cùng đoạn cấu hình để chép vào app.
3. Tab *Projects*, *Connect*: cho project đó gọi tới kho. App gọi `http://127.0.0.1:3900` ngay trong project, hoặc `http://172.17.0.1:3900` nếu app chạy trong Docker của project.

- Muốn trình duyệt của khách tải file lên hoặc xuống bằng link có chữ ký: tab *Public*, thêm một tên miền ở Cloudflare. Khi tạo link, app dùng tên miền đó làm endpoint. Không có khóa hoặc link có chữ ký thì không ai mở được file.
- Dung lượng đã hứa cho project không bao giờ được tính là chỗ trống của kho. Khi ổ đĩa sắp đầy, app chỉ đọc được, và bạn nhận cảnh báo.
- Upload nhiều phần bị bỏ dở được tự xóa sau khoảng một ngày. File đã xóa trả lại chỗ trống sau khoảng 10 phút.
- Mất điện thì kho không hỏng, nhưng file vừa tải lên trong khoảng nửa phút cuối có thể mất.
- Chưa có: xem danh sách file trong dashboard, bucket công khai không cần link có chữ ký, phiên bản cũ của file (versioning).

**Web tĩnh từ GitHub:** trang *Sites*, nút *Add site*. Nhập kho GitHub, nhánh, và loại web (Vite, Astro, HTML thường...). VPS xem kho mỗi phút một lần. Có commit mới thì tự build rồi đưa lên.

- Kho riêng tư: dashboard tạo một khóa chỉ đọc, bạn dán vào GitHub theo hướng dẫn trên màn hình. Mỗi kho một khóa.
- Build lỗi thì khách vẫn thấy bản cũ, và có thông báo ở trang *Events*. Bấm vào tên site để xem log hoặc quay lại bản trước. VPS giữ 5 bản gần nhất.
- Gắn tên miền ở menu *Domains* của site, giống như project. Chưa có tên miền thì bấm *Open preview*, chỉ bạn xem được, trên máy có `vps-connect`. Bản `vps-connect` cũ phải được cài lại một lần.
- Chỉ dành cho web tĩnh. App cần chạy server (API, Next.js SSR) thì dùng project.
- Biến môi trường được lưu trên VPS và không hiện lại. Biến bắt đầu bằng `VITE_` nằm luôn trong web, ai cũng đọc được, nên không dùng cho mật khẩu.
- Node.js 24, có npm, pnpm và Yarn. Mỗi lần build có tối đa 15 phút. Web tối đa 500 MB và 20.000 file. Không hỗ trợ submodule và Git LFS.
- Lần build đầu tiên của mỗi tháng lâu hơn vài phút, vì VPS chuẩn bị lại máy build với các bản vá mới.

### Sao lưu

Trang *Backups*. Có hai lớp, và chúng chống hai loại sự cố khác nhau:

| Lớp | Cứu được khi | Không cứu được khi |
|---|---|---|
| **Snapshot trên VPS**, tự chụp mỗi ngày | Xóa nhầm, app hỏng, cập nhật lỗi | Ổ đĩa hỏng, mất máy: snapshot nằm cùng ổ đĩa với project |
| **Bản sao ngoài VPS**, mã hóa rồi gửi lên một bucket S3 | Cả những việc trên, và khi mất cả máy | Mất mật khẩu của bản sao |

Snapshot chạy sẵn, không phải cài gì: 03:00 mỗi ngày, giữ 7 ngày. Đổi ở nút *Schedule*. VPS tắt đúng giờ đó thì nó làm bù khi bật lại. *Restore* trong menu của project có hai cách: tạo project mới bên cạnh, hoặc đưa chính project đó về lúc ấy (mất những gì đổi sau đó, kể cả các snapshot mới hơn).

**Bật bản sao ngoài VPS** (nên làm ngay), tab *Outside the VPS*, *Set up*:

1. Tạo một bucket riêng tư ở Cloudflare R2, Backblaze B2 hay dịch vụ S3 khác, và một khóa chỉ đọc và ghi được bucket đó. NAS ở nhà có S3 cũng được, nhập IP của nó với `http://`.
2. Nhập vào dashboard, bấm *Connect*. Dashboard thử ngay và nói rõ nếu sai.
3. Dashboard hiện **mật khẩu mã hóa**. Cất nó ở nơi khác máy này: trình quản lý mật khẩu, hoặc giấy. **Không có mật khẩu này thì bản sao là vô dụng khi máy hỏng, không ai khôi phục được.** Dashboard bắt nhập lại mật khẩu, rồi mới bắt đầu sao lưu.

**Khi mất cả máy:** cài VPS mới như bình thường, vào *Backups*, *Set up* với đúng bucket và folder cũ, nhập mật khẩu đã cất ở ô *Password of existing backups*, rồi bấm *Restore everything*. Project, kho S3, cài đặt, tên miền, người dùng và web tĩnh trở lại. Chỉ làm khi máy cũ đã mất hẳn. Còn phải làm bằng tay: tạo file khóa mới cho các thiết bị (trang *Events* liệt kê), và đăng nhập lại Agent Pool. Mật khẩu dashboard là mật khẩu bạn đặt khi cài máy mới.

- Database đang chạy được lưu như lúc vừa mất điện. PostgreSQL, MySQL và SQLite tự phục hồi từ trạng thái đó khi khởi động.
- Lần sau chỉ gửi phần đã đổi. Mỗi lần chỉ sao lưu một thứ, với ưu tiên CPU thấp. ZFS không có ưu tiên ổ đĩa, nên nếu mạng nhà hay ổ đĩa chậm đi thì đặt giới hạn upload trong *Schedule*.
- Mỗi tuần VPS xóa bản cũ, và tải ngẫu nhiên tối đa 500 MB về để kiểm tra. Lỗi, trễ hơn 12 giờ, hoặc không tới được bucket thì có cảnh báo.
- Ổ đĩa của project còn dưới 10% thì VPS ngừng chụp snapshot và xóa dần snapshot tự động cũ nhất, vì khi đầy thì mọi project đều dừng.
- Project đã xóa thì bản sao cuối vẫn giữ mãi, tới khi bạn chọn *Delete outside copies*.
- Không sao lưu: Agent Pool (hai nơi giữ cùng một lần đăng nhập sẽ làm hỏng nhau), file web tĩnh đã build (build lại được), Docker chạy thẳng trên VPS, lịch sử số liệu.
- Đang sao lưu hay khôi phục thì phải chờ xong mới cập nhật được VPS.

**Chống xóa bản sao:** ai chiếm được VPS thì cũng có khóa của bucket, và xóa được bản sao. Dịch vụ lưu trữ chặn được việc đó:

- Cloudflare R2: trong cài đặt của bucket, thêm ba *lock rule* bằng số ngày giữ bản sao, cho `vps/data/`, `vps/snapshots/` và `vps/keys/` (`vps` là folder đã chọn). Không khóa cả bucket, vì restic phải xóa được `vps/locks/` và `vps/index/`.
- Backblaze B2: tạo khóa không có quyền `deleteFiles`, và đặt bucket giữ phiên bản cũ đủ số ngày đó. Khi đó xóa chỉ là ẩn đi.

**Ổ đĩa thứ hai trên máy Windows** chưa dùng được. Cần thêm: agent tạo một ổ đĩa ảo trên ổ đó và gắn vào VPS, và VPS được phép định dạng, gắn nó. Nó cũng không chống được mất trộm, cháy hay mã độc trên Windows.

**Thêm thiết bị** ở trang *Devices*. Mỗi file khóa chỉ tải được một lần. File đúng chuẩn WireGuard, nên điện thoại có thể dùng ứng dụng WireGuard chính thức rồi mở `http://10.213.77.1`.

### Thêm người

Trang *People*, nút *Add person*. Đặt tên, rồi chọn quyền trên từng project:

| Quyền | Được làm |
|---|---|
| *No access* | Không thấy project đó |
| *View* | Xem trạng thái, mức dùng và tên miền |
| *Manage* | Thêm: bật, tắt, khởi động lại, mở terminal có toàn quyền bên trong project đó. Chỉ chủ VPS gắn được tên miền |

Mọi thứ khác chỉ dành cho bạn: tạo và xóa project, đổi tài nguyên, trang *Host*, *Docker*, *Services*, *Agent Pool*, terminal của VPS, SSH, thiết bị, nhật ký, cài đặt.

1. Dashboard hiện mật khẩu tạm, rồi file khóa cho thiết bị đầu tiên. Mỗi thứ chỉ hiện một lần. Đưa chúng bằng hai đường khác nhau, ví dụ file qua USB và mật khẩu qua điện thoại.
2. Người đó cài ứng dụng [WireGuard](https://www.wireguard.com/install/), nhập file khóa, bật kết nối rồi mở `http://10.213.77.1`. Dùng `vps-connect` cũng được.
3. Đăng nhập bằng tên và mật khẩu tạm trong vòng 3 ngày, rồi phải chọn mật khẩu riêng.

Mỗi thiết bị thuộc về một người, và chỉ mở được tài khoản của người đó. Các thiết bị có từ trước là của bạn. Bớt quyền, *Disable* hay *Remove* có tác dụng ngay, kể cả với terminal đang mở. Nhưng những gì người đó đã để lại trong project (chương trình chạy nền, khóa SSH, mật khẩu họ biết) thì vẫn còn, nên hãy kiểm tra project sau khi cho ai đó nghỉ.

## Agent Pool

[Agent Pool](https://github.com/Rokotix/agent-pool) chạy trên VPS như một dịch vụ riêng, và hiện trong trang *Agent Pool* của dashboard. Các thiết bị của bạn dùng chung tài khoản Claude và Codex ở đó.

```
Claude Code ── http://localhost:8789 ── vps-connect ── WireGuard ── vps-control ── Agent Pool ── Claude, Codex
```

**Cài:** mở trang *Agent Pool* và làm theo các bước ở đó. VPS tự tải Agent Pool từ GitHub, không cần máy Mac.

1. Chép khóa của VPS hiện trên trang.
2. Mở trang *Deploy keys* của kho Agent Pool trên GitHub, dán khóa vào, không chọn *Allow write access*.
3. Bấm *Install*. Lần đầu mất vài phút vì phải cài thêm Node.js.

**Cập nhật:** trang *Agent Pool* báo khi có bản mới, bấm *Update*. VPS tự xem mỗi 12 giờ, muốn xem ngay thì chọn *Check for updates* trong menu `…`. Tài khoản được giữ nguyên. Bản mới không chạy được, hoặc VPS mất điện giữa chừng, thì bản cũ chạy lại.

**Dùng:**

1. Trang *Agent Pool*, nút *Add account*. Với Claude: mở link, đăng nhập, dán mã vào. Với Codex: mở link, đăng nhập, trình duyệt dừng ở một trang không mở được, chép địa chỉ trang đó vào *Finish Codex sign-in* trong vòng 2 phút.
2. *Create key* cho từng máy, rồi chép cấu hình vào Claude Code, VS Code hoặc Codex trên máy đó. Mục CLI, IDE và Desktop app trong Settings, Connect của Agent Pool là cho chính VPS, không dùng cho máy của bạn.

Đăng nhập mới trên VPS thay vì chép dữ liệu từ Mac: hai nơi giữ cùng một lần đăng nhập sẽ làm hỏng nhau.

**Bảo mật:** Agent Pool chỉ nghe trên `127.0.0.1` của VPS. Trang của nó cần thiết bị có file khóa và phiên đăng nhập dashboard. API cần thiết bị có file khóa và khóa riêng của Agent Pool. Token nằm trong `/var/lib/agent-pool`, chỉ dịch vụ này và root đọc được. Khóa để tải từ GitHub chỉ đọc được đúng một kho đó và không rời VPS. Chương trình chạy thẳng trên VPS, và container dùng `network_mode: host`, thì gọi được Agent Pool mà không cần khóa. Project và container thường thì không.

**Gỡ:** menu `…`, *Remove*. Dashboard hỏi giữ hay xóa tài khoản. Sau đó xóa khóa cũ ở trang *Deploy keys* trên GitHub.

## Vận hành

Các lệnh có `sudo` chạy trên VPS.

| Việc | Cách làm |
|---|---|
| Cập nhật VPS | Trang *Settings*, nút *Update*. Xem phần dưới |
| Cập nhật VPS khi dashboard hỏng, hoặc thử code chưa phát hành | Trên Mac: `deploy/deploy.sh vps@vps`. Cần Go 1.27, Node.js 22.18 trở lên và SSH vào VPS (xem dưới). Mật khẩu và dữ liệu được giữ nguyên |
| Phát hành phiên bản mới | Trên Mac: viết điểm mới vào `deploy/notes.txt`, rồi `deploy/release.sh --publish` |
| Đổi khóa của agent | Trang *Host*: tạo file khóa mới, chép `vps-agent.exe` từ `C:\Program Files\VPS Agent` ra cạnh file đó rồi mở |
| Xem log cập nhật | `sudo journalctl -u "vps-control-update@*" -u vps-control-recover` |
| Xem log dashboard | `sudo journalctl -u vps-control -n 50` (thêm `-f` để xem liên tục) |
| Xem log agent | `C:\Program Files\VPS Agent\agent.log`, cần quyền quản trị viên |
| Xem log cài đặt lần đầu | `/var/log/vps-setup.log` |

**Đổi địa chỉ gọi tới VPS:** trang *Devices*, nút *VPS address*. Nhập được nhiều địa chỉ, thiết bị thử lần lượt. Địa chỉ của VPS trong mạng nhà được tự thêm vào. Các máy dùng `vps-connect` và agent tự nhận danh sách mới ở lần kết nối sau, nên hãy thêm địa chỉ mới trước khi bỏ địa chỉ cũ. Ứng dụng WireGuard chính thức thì phải sửa dòng `Endpoint` bằng tay.

**Khi nhà mạng đổi IP:** trang *Devices*, nút *Auto-update IP*. Cần một tên miền đang dùng Cloudflare và một API token có quyền `Zone:Read` và `DNS:Edit` cho tên miền đó. VPS xem IP của mình mỗi 2 phút, và ghi IP mới vào tên bạn chọn. Nó từ chối tên đang dùng cho việc khác. Ai biết tên này cũng xem được IP nhà bạn, nhưng không vào được VPS nếu thiếu khóa.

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

**Đổi mật khẩu:** nút *Change password* ở góc dưới bên trái. Các thiết bị khác của bạn phải đăng nhập lại.

**Quên mật khẩu:** vào VPS bằng SSH với đúng user đã dùng khi cài. Không dùng terminal trong dashboard, vì nó đóng ngay khi dịch vụ dừng.

```sh
sudo systemctl stop vps-control
vps-control setup
sudo systemctl start vps-control
```

Lệnh này đặt lại mật khẩu của chủ VPS. Nếu chủ không còn thiết bị nào, nó tạo thêm file khóa `/var/lib/vps-control/first-device.conf`. Thành viên quên mật khẩu thì dùng *Reset password* ở trang *People*.

File của kho S3 nằm trong `/var/lib/vps-control-storage`. Dữ liệu nằm trong `/var/lib/vps-control`: hash mật khẩu, khóa WireGuard, token Telegram và Cloudflare, khóa của bucket và mật khẩu sao lưu, lịch sử. Không chia sẻ thư mục này.

### Cập nhật

VPS tự xem có phiên bản mới không, 6 giờ một lần, và báo trong *Events*. Nó không tự cài. Khi bạn bấm *Update* ở trang *Settings*:

- Dashboard ngừng, thường chưa tới một phút, rồi bạn đăng nhập lại. Terminal, SSH và Agent Pool đi qua dashboard bị ngắt. Project vẫn chạy. Web tĩnh ngắt khoảng một giây. Tên miền của project và kho S3 chỉ ngắt một lát khi chính phần đó có thay đổi.
- Khi VPS đang tạo hay đổi một project, đang build web tĩnh, đang sao lưu hoặc đang cài Agent Pool thì phải chờ xong mới cập nhật được.
- VPS thử phiên bản mới khoảng 10 giây. Nếu nó không chạy, không trả lời, hoặc mất điện giữa chừng, VPS tự quay về phiên bản cũ cùng dữ liệu cũ. Từ khi bấm *Update* tới khi xong, dashboard không nhận thay đổi nào, nên không có gì bị mất. Chỉ số liệu và nhật ký trong lúc thử là không giữ lại.
- Gói phần mềm Ubuntu mà phiên bản mới đã cài thêm thì không bị gỡ khi quay về.
- `vps-agent` và `vps-connect` không được cập nhật theo cách này. Xem bảng ở phần Cài đặt.

**Khi kho `vps-setup` để riêng tư**, làm một lần: trang *Settings*, *Create deploy key*, chép khóa vào GitHub (kho `vps-setup`, *Settings*, *Deploy keys*, *Add deploy key*, không chọn *Allow write access*), rồi bấm *Check now*. Khóa này chỉ đọc được đúng kho đó và không hết hạn. Nếu kho công khai thì không cần khóa.

**Khóa phát hành**, tạo một lần trên Mac: `go run ./cmd/vps-release key`, rồi commit `internal/update/release.pub`. Khóa bí mật nằm ở `~/.vps-control/release.key`. Hãy sao lưu nó, và không đưa cho ai: ai có nó thì cài được mọi thứ lên VPS. Mất hoặc lộ khóa thì xóa file đó, tạo khóa mới, commit, rồi cập nhật VPS một lần bằng `deploy/deploy.sh`.

### Gỡ cài đặt

Windows *Settings*, *Apps*, *VPS Control*, *Uninstall*; hoặc mở `vps-setup.exe` rồi chọn *Remove*; hoặc trong PowerShell quyền quản trị viên: `& "C:\Program Files\VPS Control\vps-setup.exe" -remove`. Phải gõ `delete` để đồng ý. Cách nào cũng xóa máy ảo và toàn bộ dữ liệu của nó, `vps-agent`, `vps-connect`, card mạng ảo và các file đã tải. Hyper-V vẫn bật và Windows vẫn không tự ngủ, chỉnh trong cài đặt của Windows. Trên máy khác: `vps-connect uninstall`.

## Bảo mật

- **Hai lớp kiểm tra:** phải có file khóa của thiết bị, sau đó phải nhập mật khẩu của đúng người sở hữu thiết bị đó. Sai mật khẩu 5 lần trong 1 phút thì thiết bị đó phải đợi 1 phút.
- **Chỉ mở một cổng UDP.** WireGuard không trả lời gói tin không có khóa đúng. Trang web không nghe trên cổng nào của VPS, nên app và container trên VPS cũng không gọi tới được.
- **Agent không mở cổng nào trên Windows.** Khóa của nó chỉ dùng được cho việc của agent, không vào được dashboard. Nó chỉ gửi số liệu của máy, và đổi tài nguyên của đúng một máy ảo trong trần đặt trên Windows. Dù VPS bị chiếm quyền cũng không vượt được trần đó.
- **File khóa giống chìa khóa nhà:** không gửi qua chat hay đưa lên git. Mất thiết bị thì xóa nó ở trang *Devices*, khóa mất hiệu lực ngay.
- **Web của project đi qua Cloudflare Tunnel.** `cloudflared` chỉ gọi ra ngoài, chạy bằng user riêng không có quyền gì, và không tới được VPS hay mạng trong nhà. Nó vào project qua một file socket cho từng cổng, nên tường lửa của project vẫn đóng. Ai chiếm được tài khoản Cloudflare của bạn thì đổi được web mà khách thấy, nhưng không vào được mạng nhà.
- **VPS chỉ tin chữ ký, không tin GitHub.** Phiên bản mới phải được ký bằng khóa trên Mac của bạn, và phải mới hơn bản đang có. Root tự kiểm tra lại mọi thứ. Ai chiếm được kho phát hành cũng không cài được gì lên VPS và không đưa bản cũ trở lại được, nhưng giấu được bản mới. Vì vậy nếu bạn vừa phát hành mà VPS không thấy, hãy kiểm tra kho. Bộ cài cho Windows thì không có chữ ký này: chỉ tải nó từ đúng kho của bạn.
- **Kho file chạy riêng, không có mạng.** [Garage](https://garagehq.deuxfleurs.fr) chạy bằng user riêng và chỉ mở hai file socket. Project được bật chỉ tới được socket S3, nơi mỗi lần gọi đều cần khóa. Socket quản trị chỉ dashboard mở được.
- **Vào được dashboard bằng tài khoản của chủ gần như có quyền root:** user `vps` chạy dashboard dùng được `sudo` không cần mật khẩu, và nằm trong nhóm `incus-admin` và `docker`. Hãy dùng mật khẩu mạnh.
- **Code của web tĩnh không chạy trên VPS.** Mỗi lần build nằm trong một container riêng, xong là xóa. Nó ra được internet, nhưng không thấy VPS, mạng nhà, project, khóa GitHub hay biến của site khác. File kết quả do một dịch vụ riêng phát ra, dịch vụ đó chỉ đọc được các file này và không có mạng. Log che giá trị của biến, trừ giá trị ngắn hơn 6 ký tự.
- **Project dùng chung nhân Linux với VPS.** Root trong project không phải root của VPS, nhưng ngăn cách này yếu hơn máy ảo thật. Không cho người lạ chạy code trong project, và chỉ cho quyền *Manage* với người bạn tin.
- Lỗ hổng trong thư viện chỉ được vá khi bạn cập nhật: `go get -u ./... && go mod tidy`, chạy test rồi cài lại. Riêng `cloudflared`, Garage và restic thì đổi phiên bản và mã SHA-256 trong `deploy/install.sh`.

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
| `internal/server` | API cho giao diện. Mỗi đường dẫn phải ghi ai được dùng, xem `access.go` |
| `internal/accounts` | Người dùng, mật khẩu và quyền trên từng project |
| `internal/project` | Project, qua API của Incus |
| `internal/host`, `internal/agent` | Hai đầu của đường nói chuyện với máy Windows |
| `internal/terminal` | Giao diện trong cửa sổ dòng lệnh, dùng chung cho `vps-setup`, `vps-agent`, `vps-connect` |
| `internal/setup` | Phần của bộ cài không cần Windows: ổ đĩa, đĩa cấu hình, lần khởi động đầu của VPS |
| `internal/tunnel` | WireGuard và danh sách thiết bị |
| `internal/pool` | Đường tới Agent Pool |
| `internal/poolsetup` | Cài, cập nhật và gỡ Agent Pool: phần của dashboard, và phần chạy bằng root |
| `internal/deploykey` | Đọc kho trên GitHub, kho riêng thì bằng khóa của VPS |
| `internal/sites` | Web tĩnh từ GitHub: theo dõi, build, web server |
| `internal/domains` | Tên miền của project, qua Cloudflare Tunnel |
| `internal/storage` | Kho file S3, qua Garage |
| `internal/backups` | Snapshot, và bản sao ngoài VPS qua restic. Muốn sao lưu thêm một thư mục: thêm một `Folder` ở `cmd/vps-control/main.go`, chú thích ở kiểu `Folder` nói cần gì |
| `internal/cloudflare` | Phần API của Cloudflare dùng chung |
| `internal/update`, `cmd/vps-release` | Cập nhật VPS và quay về khi hỏng; ký phiên bản mới. `install.sh` cài thêm file nào thì file đó phải có trong danh sách ở `apply.go` |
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
