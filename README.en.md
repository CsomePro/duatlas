<div align="center">
  <img src="web/mark.svg" width="64" height="64" alt="">
  <h1>DuAtlas</h1>
  <p><strong>A live disk usage map for Linux servers, served from one Go binary.</strong></p>
  <p>
    <a href="README.md">简体中文</a> ·
    <a href="#quick-start">Quick start</a> ·
    <a href="#remote-access">Remote access</a> ·
    <a href="docs/guide.md">Operator guide (中文)</a>
  </p>
  <p>
    <img alt="Linux AMD64 and ARM64" src="https://img.shields.io/badge/Linux-amd64%20%7C%20arm64-334155?style=flat-square">
    <img alt="Go 1.24+" src="https://img.shields.io/badge/Go-1.24%2B-007d9c?style=flat-square">
    <img alt="Read-only Web UI" src="https://img.shields.io/badge/Web_UI-read--only-087f68?style=flat-square">
  </p>
</div>

Find the largest directory on a server, drill down to a single backup, or watch a log grow as a process writes to it. DuAtlas embeds a read-only web UI in one executable. The interface and CLI messages are currently in Simplified Chinese.

![DuAtlas treemap showing 31.5 GiB of backups in a 92.15 GiB demo dataset](docs/treemap.png)

<p align="center">
  <a href="docs/live.png">Scan in progress</a> ·
  <a href="docs/list.png">List and largest files</a> ·
  <a href="docs/mobile.png">Mobile view</a>
</p>

## Quick start

Build on Linux with Go 1.24 or later. Only the executable needs to be copied to the server.

```sh
git clone https://github.com/CsomePro/duatlas.git
cd duatlas
make build
./duatlas -watch /var/log
```

Open the **full URL** printed in the terminal, including the random key after `#`. The default listener is `127.0.0.1:8787`. DuAtlas exits **six hours after startup**, even if a scan or watch session is active. Press Ctrl+C to stop sooner.

| Task | Command |
| --- | --- |
| Inspect the current directory | `./duatlas` |
| Follow changes on a data volume | `./duatlas -watch /data` |
| Limit a session to 30 minutes | `./duatlas -timeout 30m /var` |
| Reduce scan concurrency | `./duatlas -workers 2 /srv` |

## Remote access

Choose one command on the server. Both modes default to port `8788`. Open the printed URL on another device.

```sh
# Allow other devices owned by the same Tailscale user
./duatlas -tailnet -watch /data

# Bind to a matching local interface and restrict client IPs
./duatlas -cidr 192.168.31.0/24 -watch /data
```

> [!IMPORTANT]
> **Every mode requires a key.** The UI exposes names, paths, and metadata. It cannot read file contents or delete files. Keep launch URLs and logs private. DuAtlas serves HTTP, so use a trusted network, a Tailscale tunnel, or SSH. Keep the port off the public internet.

- `-tailnet` uses the local Tailscale daemon to check peer identity. It requires Linux kernel networking and `tailscale0`. Use `-allow alice@example.com,bob@example.com` to replace the default owner check with an explicit list. Tagged servers require this list.
- `-cidr` checks the TCP peer address. Replace the example prefix with your network. Use `-port` to change the port, or specify the local IP and port with `-addr` if several interfaces match.
- For SSH, connect with `ssh -L 8787:127.0.0.1:8787 user@server`, run `./duatlas /data` on the server, and open the printed link locally.
- To keep the key out of startup logs, use `-token-file PATH` with a private file containing 24–1024 printable non-space ASCII characters. A [systemd unit](deploy/duatlas.service) is included.

## Explore the map

Each tile represents a file or directory. In the example above, backups account for **31.5 GiB**. Double-click `backups`, then `postgres`, to compare individual snapshots. Click an item for details or to copy its path. Right-click to go up one level.

| Action | Shortcut |
| --- | --- |
| Search the entire scan | <kbd>/</kbd> |
| Treemap or list | <kbd>M</kbd> / <kbd>L</kbd> |
| Show fewer or more levels | <kbd>−</kbd> / <kbd>+</kbd> |
| Open or go up | <kbd>Enter</kbd> / <kbd>Backspace</kbd> |
| Focus mode or rescan | <kbd>F</kbd> / <kbd>R</kbd> |

The scan draws progressively. The largest-files panel ranks up to 50 files under the current directory. Switch between allocated blocks and apparent size to spot sparse files. DuAtlas stays on one filesystem by default, skips symlink targets, and counts each hard-linked inode once.

With `-watch`, DuAtlas batches Linux inotify events every 250 ms and updates affected branches. Queue overflow triggers a full scan. If watch registration fails, the UI shows a warning and retries after 60 seconds. Remote writes on network mounts can go unnoticed. Press <kbd>R</kbd> to refresh the entire tree.

## Build and test

```sh
make build   # Linux binary for the host architecture
make dist    # Linux amd64 and arm64 binaries plus dist/SHA256SUMS
make test    # go vet, Go race detector, treemap layout tests
```

The build uses only the Go standard library. Without Make, run `CGO_ENABLED=0 go build -trimpath -o duatlas .`. The full test suite requires a race-enabled Go toolchain and Node.js 18 or later.

---

The treemap interaction was inspired by [SpaceSniffer](https://www.uderzo.it/main_products/space_sniffer/). DuAtlas is an independent Linux project with no affiliation to the original Windows application.
