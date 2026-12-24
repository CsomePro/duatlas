# DuAtlas 使用指南

[返回首页](../README.md) · [访问方式](#访问方式) · [密钥与退出](#密钥与退出) · [systemd](#systemd) · [扫描与监听](#扫描与监听) · [统计口径](#统计口径) · [命令行参数](#命令行参数)

## 访问方式

默认监听 `127.0.0.1:8787`。所有模式都需要访问密钥。程序只提供 HTTP 服务，远程使用时请通过 Tailscale、SSH 或受保护的 HTTPS 反向代理连接。不要把端口直接映射到公网。

### 从局域网或 Tailnet 按网段访问

```sh
./duatlas -cidr 192.168.31.0/24 -port 9090 /data
./duatlas -cidr 100.64.0.0/10 -watch /data
```

选择符合环境的一条命令。程序在已启用的网卡中寻找匹配的本机 IP，只绑定该 IP 和网卡。请从其他设备直接打开终端中显示的完整 IP 链接。默认端口为 `8788`。

- 支持单个 IPv4 或 IPv6 前缀，拒绝 `/0`。如果存在多个匹配地址，使用 `-cidr 192.168.31.0/24 -addr 192.168.31.10:8788` 指定本机地址和端口。网卡或 IP 变化后请重启。
- 根据 TCP 对端 IP 检查来源，要求请求的 Host 使用监听 IP。程序忽略代理转发的来源地址。浏览器还要提供访问密钥，才能读取扫描数据或重新扫描。
- `100.64.0.0/10` 是 [Tailscale 常用的共享地址段](https://tailscale.com/docs/concepts/tailscale-ip-addresses)，其他网络也可能使用。启动时请确认打印的网卡名。按网段访问只检查网络来源和密钥。需要按账号授权时，使用下方的 `-tailnet` 模式。

### 通过 Tailscale 账号访问

```sh
# 同一个 Tailscale 个人账号的其他设备
./duatlas -tailnet -watch /data

# 只允许列出的个人账号
./duatlas -tailnet -allow alice@example.com,bob@example.com -port 9090 /data
```

在另一台设备的浏览器里打开终端打印的链接。MagicDNS 和 IP 链接使用同一个随机密钥。服务只绑定 Linux 的 `tailscale0` 网卡和本机 Tailscale IPv4。需要正常运行的 `tailscaled`、可访问的 `/var/run/tailscale/tailscaled.sock` 和内核网络模式。

- 每个数据请求通过本机 [Tailscale LocalAPI](https://tailscale.com/docs/concepts/tailscale-identity) 的 WhoIs 校验设备和账号。身份不明或守护进程不可用时拒绝访问。服务拒绝服务器自身回连、带标签的客户端和通过子网路由间接接入的设备。
- `-allow` 的值为完整的 Tailscale 个人登录名，会**替换**默认同账号规则。带标签的服务器需要显式指定该参数。共享电脑上的使用者会继承设备的网络身份，请保管好密钥。
- DuAtlas 不会修改 Tailnet 配置。网络策略仍须允许访问目标 TCP 端口，可以用 [Grants](https://tailscale.com/docs/features/access-control/grants/grants-explained) 缩小范围。更换服务器的 Tailscale 账号、标签或 IP 后请重启服务。

### 通过 SSH 访问

在自己的电脑上运行以下命令，把 `user@server` 换成 SSH 登录地址。

```sh
ssh -L 8787:127.0.0.1:8787 user@server
```

在刚打开的远程终端中运行 `~/duatlas /var`。保持 SSH 会话打开，在本地浏览器粘贴终端输出的完整链接。使用 HTTPS 反向代理时也可以让后端只绑定回环地址，代理要在站点根路径转发请求，并保留应用的 `Authorization` 请求头。

## 密钥与退出

默认每次启动都会生成随机密钥。请复制完整链接，包括 `#` 后的内容。页面读取密钥后会从地址栏移除它，并在当前标签页的会话存储中保留密钥。后续数据请求使用 Bearer 认证。页脚的「锁定」可清除本标签页的密钥。请勿公开带密钥的链接、启动日志或终端截图。

默认从程序启动起计时 **6 小时**。使用 `-timeout 30m`、`-timeout 2h` 或 `-timeout 1h30m` 调整时长。访问、刷新、重扫和文件变化都不会延长时限。按 Ctrl+C 可提前停止程序。到期时程序正常退出并释放端口，已打开的页面清除结果和保存的密钥。暂停的后台页面恢复后会检查时限。用户已经复制或保存的内容无法撤回。

### 固定密钥

首次使用时生成一次。下面的命令在目标文件存在时会拒绝覆盖。

```sh
mkdir -p ~/.config/duatlas
(umask 077; set -C; openssl rand -hex 32 > ~/.config/duatlas/token)
./duatlas -tailnet -token-file ~/.config/duatlas/token /usr
```

在网页中输入文件里的值。密钥文件必须是普通文件，只允许所有者访问，建议权限为 `0600`。密钥为单行 24 至 1024 个可见 ASCII 字符，启动时读取。使用固定密钥时，程序不会把密钥打印到日志或放进链接。更换密钥后重启服务。

## systemd

[示例单元](../deploy/duatlas.service) 使用非 root 的动态用户，通过 Tailscale 访问，默认扫描 `/usr`。请先确认服务用户能读取目标目录和访问 Tailscale 套接字。

```sh
sudo install -m 0755 ./duatlas /usr/local/bin/duatlas
sudo install -m 0644 deploy/duatlas.service /etc/systemd/system/duatlas.service
sudo systemctl daemon-reload
sudo systemctl start duatlas
sudo journalctl -u duatlas -n 10 --no-pager
```

默认随机链接会写入 systemd 日志，请限制日志访问权限。示例设置了 `Restart=on-failure`，达到运行时限后不会自动重启。需要新会话时运行 `sudo systemctl start duatlas`，提前停止用 `sudo systemctl stop duatlas`。

- 按网段访问时，把 `ExecStart` 改为 `/usr/local/bin/duatlas -cidr 192.168.31.0/24 -watch /data`。普通局域网可移除依赖 `tailscaled.service` 的三行。
- 动态用户使用固定密钥时，可在 `[Service]` 中添加 `LoadCredential=token:/etc/duatlas/token`，将启动行改为 `ExecStart=/usr/local/bin/duatlas -tailnet -token-file %d/token /usr`。密钥源文件应由 root 保管并设为 `0600`。详见 [systemd.exec](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)。

## 扫描与监听

首次扫描和按 `R` 重扫时，树图根据已经统计的磁盘占用绘制。页面显示最近扫描的目录、平均每秒处理的项数和累计文件数。扫描前总项数未知，因此界面显示已处理数量。预览最多 3 层、384 个矩形，每个目录优先展示最大的 64 项，其余合并。完成后可浏览 1 至 5 层，在列表里查看全部项目。小目录可能在浏览器打开前就已经扫完。

重扫时可以点击「查看上次结果」继续浏览。完成后自动恢复原来的目录。当前目录已经被移除时，会退到最近一个仍然存在的上级目录。刷新页面只读取现有结果。

### 持续更新

启用 `-watch` 后，程序在枚举每个目录前注册 Linux inotify 监听，每 250 毫秒合并事件。文件增长、截断、创建、删除或改名时，程序重新读取受影响的名称和父目录元数据，向上更新占用和数量。新建或移入的子目录会单独扫描。浏览器通过带密钥的长轮询接收更新通知，再获取当前视图。点击页脚「实时监听」可以查看监听目录数和最近更新时间。

- 每个可读目录占一个监听名额，进程需要访问 `/proc/self/fd`。如果无法建立完整监听，页面会提示「监听受限」和原因，程序在 60 秒后重新扫描并尝试恢复。可用 `cat /proc/sys/fs/inotify/max_user_watches` 查看每个用户的监听上限。
- 如果内核或程序的事件队列溢出、硬链接关系改变，或无法安全判断变更范围，程序会重新扫描以校正结果。连续自动校验至少间隔 5 秒。
- [inotify](https://man7.org/linux/man-pages/man7/inotify.7.html) 无法可靠捕获网络盘上其他主机发起的写入、部分内存映射写入及挂载点变化。此时可按 `R` 复核。根目录被移动或删除后，请重新选择路径并启动程序。

### 并发与性能

扫描器按每批最多 256 个名称读取目录，并行处理子目录和大目录中的不同批次。Linux 上通过相对目录文件描述符的 `openat` 和 `fstatat` 读取元数据。目录项不包含分配块数和逻辑长度，仍需逐项检查。默认并发数取 Go 可用的逻辑处理器数和 8 中较小的值。机械盘或繁忙的服务器可先试 `-workers 1`。

一次开发机热缓存测试中，`/usr` 共有 296,492 项。交替运行 5 轮的中位数为单路 992 ms、8 路 326 ms、16 路 244 ms。该结果只代表当时的环境。冷缓存、存储介质、文件系统和并发负载都会影响耗时。可在自己的机器上运行以下测试，对比 1、4、8、16 路。测试会多次遍历指定目录。

```sh
DUATLAS_BENCH_ROOT=/usr go test -run '^$' -bench '^BenchmarkScan$' -benchtime=3x -benchmem
```

## 统计口径

| 页面指标 | 统计内容 | 本地对照 |
| --- | --- | --- |
| 磁盘占用 | Linux 的 `st_blocks × 512`，包含目录自身的块 | `du -sx -B1 /data` |
| 文件大小 | 普通文件和符号链接的逻辑长度 | `du -sx --apparent-size -B1 /data` |

稀疏文件的两个值可能相差很大。对照结果还受 `du` 版本、权限和扫描期间的文件变化影响。硬链接只计入首次遇到的路径，并发扫描时这个路径可能变化。符号链接只统计链接本身。程序根据设备号和 inode 去重目录，避免重复遍历绑定挂载。压缩、写时复制和共享数据块会影响实际可释放的空间。

扫描结果只保存在内存中，文件越多，占用的内存越大。重新扫描时会短暂同时保留新旧两份索引。程序会跳过不可读的目录，并在扫描详情中列出最多 20 条错误。

## 命令行参数

参数放在目录前面，省略目录时扫描当前目录。

| 参数 | 行为 |
| --- | --- |
| `-watch` | 持续监听本地文件变化，默认关闭。 |
| `-timeout 6h` | 从启动开始计算运行时长，必须大于零。 |
| `-workers 8` | 并发扫描数，可选 1 到 64。默认最多 8 路。 |
| `-cross-fs` | 允许跨设备遍历。扫描根目录为 `/` 时仍跳过顶层的 `/proc`、`/sys` 和 `/dev`。 |
| `-addr 127.0.0.1:8787` | 监听 IP 和端口。端口为 `0` 时由系统分配。 |
| `-cidr 192.168.31.0/24` | 按指定网段绑定本机 IP 并限制来源。与 `-tailnet` 互斥。 |
| `-tailnet` | 只绑定 `tailscale0`，默认只允许同一账号的其他设备。 |
| `-allow alice@example.com` | 指定可访问的 Tailscale 个人登录名，用逗号分隔，替换默认账号规则。 |
| `-port 9090` | 指定网段或 Tailnet 模式的端口，默认 `8788`。与 `-addr` 互斥。 |
| `-token-file 路径` | 从私有文件读取固定密钥，替代启动时生成的随机密钥。 |
| `-h` | 显示使用说明。 |
