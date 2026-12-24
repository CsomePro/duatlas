<div align="center">
  <img src="web/mark.svg" width="64" height="64" alt="">
  <h1>DuAtlas</h1>
  <p><strong>把 Linux 服务器的磁盘占用画成一张会更新的地图。</strong></p>
  <p>
    <a href="README.en.md">English</a> ·
    <a href="#快速开始">快速开始</a> ·
    <a href="#从另一台设备访问">远程访问</a> ·
    <a href="docs/guide.md">使用指南</a>
  </p>
  <p>
    <img alt="Linux AMD64 and ARM64" src="https://img.shields.io/badge/Linux-amd64%20%7C%20arm64-334155?style=flat-square">
    <img alt="Go 1.24+" src="https://img.shields.io/badge/Go-1.24%2B-007d9c?style=flat-square">
    <img alt="Read-only Web UI" src="https://img.shields.io/badge/Web_UI-read--only-087f68?style=flat-square">
  </p>
</div>

服务器的磁盘快满了，先看最大的色块。双击目录往里找，就能从整块数据盘一路定位到某个备份文件。加上 `-watch`，还可以看着日志文件随写入变大。

![DuAtlas 的交互树图。演示目录共 92.15 GiB，其中备份占 31.5 GiB](docs/treemap.png)

<p align="center">
  <a href="docs/live.png">边扫边画</a> ·
  <a href="docs/list.png">列表与最大文件</a> ·
  <a href="docs/mobile.png">手机视图</a>
</p>

## 快速开始

DuAtlas 把中文 Web 界面嵌进一个 Go 可执行文件。运行时只需要这个文件，服务器无需安装 Node.js、数据库或额外的 Web 服务。

在装有 Go 1.24 或更高版本的 Linux 主机上运行以下命令。

```sh
git clone https://github.com/CsomePro/duatlas.git
cd duatlas
make build
./duatlas -watch /var/log
```

在本机浏览器打开终端打印的**完整链接**，包括 `#` 后的随机密钥。默认监听 `127.0.0.1:8787`，启动满 **6 小时**后自动退出。按 Ctrl+C 可以提前停止。

| 想做什么 | 命令 |
| --- | --- |
| 查看当前目录 | `./duatlas` |
| 持续观察数据盘 | `./duatlas -watch /data` |
| 临时排查半小时 | `./duatlas -timeout 30m /var` |
| 降低扫描并发 | `./duatlas -workers 2 /srv` |

## 从另一台设备访问

把 `duatlas` 复制到服务器，按访问范围选择一条命令。网段和 Tailnet 模式默认使用端口 `8788`，启动后在另一台设备上打开终端给出的链接。

```sh
# 只允许同一个 Tailscale 个人账号的其他设备
./duatlas -tailnet -watch /data

# 只允许指定网段内的设备，按实际网络修改 CIDR
./duatlas -cidr 192.168.31.0/24 -watch /data
```

> [!IMPORTANT]
> **所有模式都需要密钥。** 网页只展示文件名、路径和元数据，不能读取文件正文或删除文件。链接和启动日志可能包含密钥，请勿公开。服务使用 HTTP，请通过可信网络、Tailscale 或 SSH 隧道访问，避免直接暴露到公网。

[按账号授权与 SSH 转发](docs/guide.md#访问方式) · [固定密钥](docs/guide.md#固定密钥) · [systemd 部署](docs/guide.md#systemd) · [全部参数](docs/guide.md#命令行参数)

## 看懂这张图

上图使用演示数据。绿色的 `backups` 占了 **31.5 GiB**，其中 `postgres` 占了 **19.7 GiB**。双击它，就能比较两份完整备份和归档日志的大小。单击文件可以查看详情、复制路径，右键返回上级目录。

| 操作 | 快捷键 |
| --- | --- |
| 搜索整个扫描范围 | <kbd>/</kbd> |
| 树图、列表 | <kbd>M</kbd> / <kbd>L</kbd> |
| 调整树图层级 | <kbd>−</kbd> / <kbd>+</kbd> |
| 进入选中的目录、返回上级 | <kbd>Enter</kbd> / <kbd>Backspace</kbd> |
| 专注模式、重新扫描 | <kbd>F</kbd> / <kbd>R</kbd> |

- **边扫边画**。扫描还在进行时就能看到空间分布。重扫期间可以切回上次结果继续浏览。
- **找出大文件**。右侧「最大文件」递归列出当前目录下最大的 50 个文件。双击即可定位到列表里的对应行。
- **追踪变化**。`-watch` 使用 Linux inotify，每 250 毫秒合并事件。文件增长时，相关目录的占用会一起更新。事件队列溢出时自动重新校验。
- **对照两种大小**。「磁盘占用」统计已分配的块，「文件大小」统计逻辑长度。稀疏文件的两个值可能相差很大。

默认只扫描同一文件系统，不跟随目录内的符号链接。硬链接只计一次。不可读的目录会显示在扫描详情里。网络盘上的远端写入可能不会触发本机通知，可按 <kbd>R</kbd> 复核。[了解扫描方法与限制](docs/guide.md#扫描与监听)

## 构建与测试

```sh
make build   # 当前架构的 Linux 可执行文件
make dist    # Linux amd64、arm64 和 dist/SHA256SUMS
make test    # go vet、Go 竞态检测、树图布局测试
```

构建只用 Go 标准库，也可以直接运行 `CGO_ENABLED=0 go build -trimpath -o duatlas .`。完整测试需要支持竞态检测的 Go 环境和 Node.js 18 或更高版本。

---

DuAtlas 的矩形树图交互受 [SpaceSniffer](https://www.uderzo.it/main_products/space_sniffer/) 启发。它是为 Linux 服务器独立开发的项目，与 Windows 原版无隶属关系。
