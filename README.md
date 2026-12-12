# JuiceFS 管理控制台

通过 Web 管理 JuiceFS 社区版文件系统。控制台使用一个部署时指定的超级管理员账号。Go SDK 处理目录、权限、配额和挂载客户端查询，配套客户端 `djfs` 处理卷初始化、备份、恢复、一致性检查和垃圾回收。运行控制台无需 FUSE。

## 从源码构建

需要 Go 1.25.10 或更新版本、C 编译器、Node.js 22.12 或更新版本、npm、Make、Python 3.8 或更新版本和 patch。

```sh
make -j8 build
```

执行 `make -j8` 会生成 `bin/juicefs-console` 和 `bin/djfs`。前端页面编入 Console。配套客户端 `djfs` 基于 JuiceFS v1.4.2 构建，包含 Token 挂载和服务端元数据处理功能。构建脚本校验上游模块的校验和。部署时将两个制品放在同一目录，或使用 `-djfs` 指定配套 CLI 的路径。

## 下载发布版本

发布的 `djfs` 客户端支持 Linux 和 macOS 的 amd64、arm64，以及 Windows 的 amd64。需要部署 Console 时，选择包含 `juicefs-console` 和同版本 `djfs` 的 Linux 或 macOS 压缩包。下载后可使用该版本的 `SHA256SUMS` 核对文件。[GitHub Releases](https://github.com/GatewayJ/dj-console/releases)

提交或更新 PR 会运行前端、Console 和配套客户端的单元测试。发布 GitHub Release 时，工作流按 Release 的标签构建程序，并将压缩包和校验文件上传到该 Release。

## 使用卷 Token 挂载

在 Console 中打开 PostgreSQL 和 S3 卷的「挂载连接」，下载 Token 文件。在挂载主机上安装本项目编译的 `djfs` 和 FUSE，信任 Console 的 HTTPS 证书，执行页面提供的命令。以下命令挂载名为 `demo-volume` 的卷。

```sh
chmod 600 ./demo-volume.token
./djfs mount --token-file ./demo-volume.token djfs://console.example.com/demo-volume /mnt/demo
```

管理员也可以通过 `POST /api/volumes/{name}/mount-token` 获取 `Token` 和 `URL`，请求使用管理员会话 Cookie。同一卷在重新签发前重复下载的 Token 相同。签发使用 Console 的 32 字节密钥、卷名、元数据库地址和卷 UUID。重新格式化产生新的 UUID 后，需要重新获取 Token。`DJFS_TOKEN_FILE` 可以指定 Token 文件路径。

挂载主机通过 HTTPS 向 Console 提交卷 Token 并建立会话。Console 验证 Token，通过私有 Unix socket 将常规 RPC 交给独立的 Metadata Server。Metadata Server 使用配套 CLI 中 JuiceFS v1.4.2 的 PostgreSQL 驱动执行原生事务。数据库账号留在服务端。挂载要求现有卷具备 v1.4.2 所需的表，挂载时只检查表是否存在。当前 RPC 地址需要 Console 的 TLS 监听端口。

客户端和 Console 在挂载时协商只读长连接。串行读取使用一条 TLS 连接。多个查询同时到达时，客户端按需建立连接，每个挂载最多使用 16 条只读连接。每个 Console 进程最多允许 256 条额外只读连接，空闲 45 秒后关闭。每条连接都需要验证卷 Token 和会话 ID。每次请求传递调用者身份和参数，保留 JuiceFS 原来的权限检查和事务。新版客户端和 Metadata Server 通过 `X-Djfs-Read-Format: 2` 协商紧凑编码，支持 `GetAttr`、`Lookup`、`GetXattr`、`Access`、`GetFacl` 和 `StatFS`。旧版本可继续通过长连接执行 `GetAttr` 和 `Lookup`。代理需要支持 HTTP/1.1 的 `Upgrade: djfs-read-v1`。代理不支持升级、连接全部繁忙、请求超过 64 KiB 或连接中断时，客户端自动使用普通 HTTPS RPC。写入、加锁和 STS 刷新继续使用普通 RPC。

Linux 客户端访问 `localhost` 或回环 IP 时，会尝试使用同机只读通道。Console 通过 HTTPS 验证卷 Token 和会话后，客户端与 Metadata Server 使用该连接内的一次性随机密钥相互验证。双方处于同一个 Linux 网络命名空间时，可以通过独立的 Unix socket 传输只读请求。这个 socket 使用 Linux 抽象地址，连接建立后立即停止监听。原 HTTPS 连接保持打开，断开时同机通道随之关闭。跨主机访问继续使用 HTTPS。可在客户端设置 `DJFS_LOCAL_READ=0` 关闭同机通道。

Metadata Server 使用带参数的固定 SQL 读取单个 inode、目录项和扩展属性。`GetAttr` 和 `Lookup` 在已有连接池上使用 pgx 直接解码单行结果。查询结果沿用 JuiceFS 的属性转换和错误处理。事务内部的读取继续使用当前事务，确保能够看到该事务中尚未提交的修改。

读取目录时，Metadata Server 使用一条 PostgreSQL 查询取得一页按名称排序的目录项和所需属性。客户端打开目录句柄时可接收 JuiceFS 已取得的首批结果，并在读取到最后一页时识别目录结尾。每个句柄独立记录读取位置，目录项新增或删除时更新句柄。客户端和服务端任意一方使用旧版本时，继续使用原有分页接口。

同一 Metadata Server 中，使用相同 PostgreSQL 连接配置的挂载共享一个 `database/sql` 连接池。数据库、账号、密码、连接参数、`search_path` 或表名前缀不同的配置分别使用独立的连接池。每个挂载保留独立的 JuiceFS 会话、事务、文件句柄、文件锁和回调。最后一个使用者退出后，对应连接池关闭。每个连接池默认最多使用 32 条连接，卷连接地址中较小的正数 `max_open_conns` 仍然生效。为 PostgreSQL 设置连接总数时，需要为其他连接池、Console 管理操作以及其他程序预留连接。

文件数据由客户端使用卷原有的 `s3` 或 `minio` 驱动直接读写。单个存储桶和使用 `--shards` 创建的卷都支持 Token 挂载。对于分片卷，客户端按 JuiceFS 的规则选择存储桶。每个存储桶单独缓存 STS 凭证，并发请求共享该缓存。客户端签名时检查有效期，在到期前约一分钟使用同一个卷 Token 向 Console 申请新凭证。

Console 使用 `object_storage` 中对应服务的账号调用 STS AssumeRole，将每份凭证限制在指定存储桶内的卷对象前缀。卷格式中的服务地址需要与部署配置相符，配置了 `client_endpoint` 时，挂载主机使用该地址访问对象。只读挂载获得只读 STS 凭证。`--check-storage` 在只读挂载时检查每个存储桶内卷前缀的读取权限。只接入现有卷时，Console 可使用卷登记的数据库账号，并省略用于创建新卷的 `postgres.metadata`。默认挂载指南提供 Token 命令。需要原生 PostgreSQL 连接信息和 CSI 配置的管理员可在挂载连接页面查看原生连接指南。

支持 AssumeRole 的 MinIO 使用原有 `object_storage[].endpoint`。独立 STS 服务可在对应的 `object_storage` 项中配置 `sts`。以下示例使用 AWS 区域服务。

```json
{"endpoint":"https://sts.eu-west-1.amazonaws.com","region":"eu-west-1","role_arn":"arn:aws:iam::123456789012:role/juicefs-mount"}
```

Console 重启后，挂载客户端使用原卷 Token 和会话 ID 自动恢复连接。Metadata Server 保留原 JuiceFS 会话、打开的文件和文件锁。重启期间尚未发出的请求会等待连接恢复。已经发出、执行结果未知的修改会向调用方返回 `EIO`。单个元数据 RPC 的请求体上限为 64 MiB，超过上限会返回 `E2BIG`。文件内容直接通过 S3 传输。

恢复需要原 Metadata Server 仍在运行、卷连接和签发密钥有效，并且新 Console 可以读取同一个私有目录。目录由 `-mount-state-dir` 指定，要求服务账号拥有该目录且权限为 `0700`。默认目录位于系统临时目录，名称由服务账号和配置文件路径确定。Metadata Server 在最后一个客户端请求结束后保留会话 90 秒。会话到期或 Metadata Server 退出时，原挂载的后续元数据请求会返回 `ESTALE`。停止使用这个挂载的应用，卸载原挂载点，按连接指南使用卷 Token 重新挂载，然后重新打开文件并获取应用需要的文件锁。已经成功执行 `fsync` 的文件可在新挂载上读取。

### 管理挂载凭证

「文件系统 → 连接指南」默认读取不含密码和 Token 的指南。管理员点击「下载 Token 文件」或「复制 Token」时才获取卷 Token。复制后请注意系统剪贴板和历史记录。页面显示只读或读写权限、活跃 RPC 挂载数、对象存储和 STS 配置。使用「查看 djfs 客户端」核对服务器提供的系统、架构、版本及 SHA-256，其他平台请从相同源码构建。数据库直连指南保留在单独的入口。

重新签发或撤销 Token 会断开使用旧 Token 的所有 RPC 挂载。确认弹窗会重新读取活跃挂载数量，管理员每次都需要输入完整卷名。请先通知使用者保存文件并卸载。已经签发的 S3 临时凭证在到期前仍可能有效。撤销后可重新签发，原 Token 继续失效。Console 在专用 schema 的 `mount_tokens_*` 表保存卷身份摘要、随机版本和撤销状态。请随卷登记一起备份并恢复该表。旧版 Console 无法识别新版本和撤销记录，回退或恢复旧备份前应核查凭证有效性。JuiceFS 的表和对象格式保持原样。

### 运行监控

登录后选择「系统概览」「元数据服务」或「对象存储」。页面每 10 秒采样，切换到后台标签页会暂停请求。监控通过本机 Unix socket 读取服务数据，查询不会启动空闲的元数据服务、延长挂载租约或主动调用 STS。

| 页面 | 数据说明 |
| --- | --- |
| 元数据服务 → 连接池 | 当前连接数、使用中、空闲、上限、累计等待次数和平均等待时间。事务重试合计来自当前活跃会话。 |
| 元数据服务 → RPC 性能 | 最近 60 秒的每秒请求数、启动以来的累计请求数、错误数和服务端处理时间 P50、P95、P99。延迟取直方图分组上限，错误包括 ENOENT 等文件系统返回值。 |
| 元数据服务 → 会话恢复 | 本次 Console 启动后恢复成功、等待恢复、重试和失败的会话记录。 |
| 对象存储 | 按服务查看卷和存储桶绑定、STS 配置、签发结果和活跃会话中的最早到期时间。重启后需要等到下次签发才有新记录。 |
| 文件系统 → 挂载客户端 | 通过卷名和 SID 关联挂载方式、当前读取连接、打开的 inode 数、锁和挂载参数。RPC 重试数由客户端在已有的会话轮询中上报，最近活动可能包含其他 RPC。 |
| 文件系统 → 监控记录 | 保留 Prometheus 客户端指标和容量历史。卷内 RPC 统计在最后一个会话关闭后清除。 |

管理 API 需要管理员登录。通过 `GET /api/monitoring` 读取服务快照，增加 `?volume=卷名` 只读取单卷会话和操作统计。查看 `/swagger/` 可获得请求参数、返回字段和 Token 管理接口说明。

在具备 PostgreSQL、MinIO、FUSE 和 Chromium 的测试环境中，执行 `make smoke-monitor` 会创建临时卷，验证双挂载、会话恢复、CLI 下载、Token 管理和界面展示。可用 `MINIO_BIN` 指定服务程序，用 `DJFS_TEST_CLIENT_IMAGE` 指定带 Python 和 FUSE 的本地 Docker 镜像。设置 `DJFS_TEST_POOL_LIMIT=16` 可验证独立管理的元数据服务。

总览页面请求 `GET /api/monitoring?view=summary`。会话页使用 `view=sessions&offset=0&limit=50`，每页最多 100 条。按卷请求 `view=operations&volume=<卷名>` 可以检查 RPC 操作。原有 `GET /api/monitoring` 继续提供完整快照。分页请求之间会话集合可能改变。

### 独立运行 Metadata Server

使用同一 Unix 用户在两个终端启动以下服务，保证两者可以访问同一个私有目录。Docker 和 systemd 部署可以分别管理这两个服务。独立部署时，连接数上限由 Metadata Server 的 `-max-open-conns` 指定。

```sh
./bin/juicefs-console meta-server -mount-state-dir /run/djfs/mounts -max-open-conns 16
```

```sh
./bin/juicefs-console -config ./console.json -listen :19120 \
  -tls-cert ./tls.crt -tls-key ./tls.key \
  -mount-state-dir /run/djfs/mounts -external-meta-server
```

使用 `-external-meta-server` 时，Console 只连接指定目录中的 `metadata.sock`。省略该参数时，Console 在首次挂载时自动启动独立进程，使用 Console 的 `-max-open-conns` 参数。自动启动的进程连续两分钟没有挂载会话和新请求时退出。保留旧命令 `mount-worker-launcher` 和参数 `-external-mount-workers` 作为别名。

### 跨主机 HTTPS 读取

多台客户端运行大量 `stat` 时，建议为 Metadata Server 配置独立 TLS 只读端口。部署后使用远程客户端访问文件，并在监控页确认对应会话显示「HTTPS 直达」。[查看 ECS 对照测量与挂载参数](docs/ecs-performance.md)

默认通过 Console 端口传输 RPC。需要减少跨进程转发时，可以在启动 Metadata Server 时配置独立的 HTTPS 端口。下面的命令适用于 Console 和 Metadata Server 共用同一主机名、客户端可以访问该主机的 19121 端口的部署。将示例地址替换为服务端的实际监听地址。

```sh
DJFS_READ_LISTEN=192.0.2.10:19121 \
DJFS_READ_TLS_CERT=/etc/djfs/tls.crt \
DJFS_READ_TLS_KEY=/etc/djfs/tls.key \
./bin/juicefs-console meta-server -mount-state-dir /run/djfs/mounts -max-open-conns 16
```

使用自动启动方式时，在 Console 进程设置同样的三个环境变量。已有 Metadata Server 会继续使用启动时的配置。请在没有活跃挂载的维护时段变更配置。证书必须对挂载地址中的主机名有效，客户端需要信任签发机构。防火墙仅允许挂载客户端访问此端口。负载均衡器需要使用 TCP 透传，将连接交给持有该会话的 Metadata Server，并保留端口号。

客户端仍使用原来的 `djfs://` 地址和卷 Token。Console 验证会话后，Metadata Server 在受保护的连接内发送一次性随机值。新连接只发送该值的 SHA-256 摘要。客户端校验证书，并用随机值验证服务端针对本次 TLS 连接生成的 HMAC。独立端口只接收上文列出的六种只读操作，控制连接关闭时读取连接也会关闭。写入、锁、STS 和会话管理继续经过 Console。

旧客户端和未启用独立端口的服务端继续使用原协议。独立端口无法连接、证书校验失败或代理终止了第二条 TLS 连接时，客户端可以通过 Console 继续读取。在客户端设置 `DJFS_DIRECT_READ=0` 可以关闭独立 HTTPS 连接。Linux 回环地址默认优先使用同机通道，测试回环 HTTPS 时需同时设置 `DJFS_LOCAL_READ=0`。

通过 `djfs://` 可以挂载文件系统、读取指标、查询会话和配额、读取已启用的卷变更日志，以及导出已移除密钥的 JSON 或原生二进制元数据备份。二进制备份可使用原版 JuiceFS 的 `load --binary` 恢复。格式化、销毁、恢复、修改卷配置和保留原始密钥的备份使用 Console 管理功能或原生元数据连接。

`make test` 包含 STS 刷新测试。`make smoke-rpc` 使用临时 PostgreSQL、MinIO 和两个 Linux FUSE 挂载点验证单桶 S3 卷和分片 MinIO 卷的文件操作、会话、指标、备份及数据库表结构。重启测试在同一文件描述符上检查读写、已删除文件和两种文件锁。运行测试需要 `pg_config`、`minio`、`openssl` 和 FUSE 挂载权限。可以使用 `MINIO_BIN` 指定支持 S3 和 STS 的 MinIO 服务端。将 `JUICEFS_UPSTREAM_CLI` 设为原版 v1.4.2 程序的绝对路径，可附加验证原版与 RPC 挂载之间的双向读写。设置 `DJFS_TEST_CLIENT_IMAGE` 可以在具备 Python 和 FUSE 的容器中运行客户端。设置 `DJFS_TEST_CONSOLE_IMAGE` 时，分片卷测试会启动两个独立容器，分别运行 Console 和 Metadata Server。

`make smoke-scale` 在 Linux 上使用一个测试进程创建 1,000 个独立的内核 FUSE 挂载，每个挂载都使用自己的 RPC 客户端、VFS 和原生 SID。测试对照 `/proc/self/mountinfo` 和 `jfs_session2`，在强制重启 Console 后检查所有 SID 的心跳、跨挂载查询和重命名，并在卸载后检查连接释放和表结构。默认使用 16 条元数据连接，临时 PostgreSQL 的 `max_connections` 为 24。可执行 `python3 -B tests/rpc_scale.py --count 1000 --pool-limit 16` 调整测试规模。测试需要足够的文件描述符和线程配额，建议使用 `DJFS_TEST_CLIENT_IMAGE` 将挂载限制在独立容器中。

`JUICEFS_UPSTREAM_CLI=/path/to/juicefs-1.4.2 DJFS_TEST_POOL_LIMIT=16 make benchmark-rpc` 使用原版直连挂载和 RPC 挂载访问同一临时卷，交替执行四轮测试，报告每项操作的吞吐量、P50、P95 和 P99。每次只执行一项操作，文件写入包含 `fsync`，首次读取使用另一挂载点并校验内容。使用 `python3 -B tests/rpc_benchmark.py --json` 可导出原始样本。

如需量化版本变化，保留上一个版本的客户端与 `juicefs-console`。设置相同的 `JUICEFS_UPSTREAM_CLI` 后执行 `python3 -B tests/rpc_stat.py --previous /path/to/previous/bin > stat-comparison.json`。测试会启动两套独立的 Console 和 Metadata Server，轮换三种挂载的执行顺序，在同一个文件上比较原版直连、优化前 RPC、当前 RPC 的 `stat`。使用 `--workers 16` 可以测试 16 路并发，每个线程访问各自的文件。三组挂载访问相同的一组文件，吞吐量按每轮经过的时间计算。使用 `--operation getxattr` 比较扩展属性读取，使用 `--operation listdir --entries 1000` 比较列出 1,000 个文件的耗时。

使用 `--tls-only` 单独测量经 Console 转发的 HTTPS 只读请求。`--direct-read` 启用独立 HTTPS 端口并检查该端口是否有双向流量。`--isolated-network` 创建内部 Docker 网桥和两个独立的网络命名空间，`--one-way-delay-ms 0.5` 在两个方向各增加 0.5 毫秒延迟。`--rate-mbit 10` 将两个方向的带宽分别限制为 10 Mbit/s。这些参数也适用于 `tests/rpc_scale.py`。使用 `--check-visibility` 在测速前检查原版直连修改文件后 RPC 挂载能否立即看到变化，运行该检查的客户端需具有 Linux root 权限，以便测试不同用户访问同一路径。

[查看跨网络 HTTPS 性能及 1,000 个并发挂载测试](docs/https-rpc.md) · [查看上一轮同机和 HTTPS 对照](docs/stat-rpc.md) · [查看目录和扩展属性性能](docs/read-performance.md) · [查看多连接版本的测试和耗时分析](docs/metadata-server-validation.md)

## 使用 Docker 部署

在项目根目录执行以下命令。Docker 会从源码构建 Console，并将 `djfs` 安装到运行镜像。支持 Linux amd64 和 arm64。PostgreSQL 和对象存储由外部服务提供。

```sh
make -j8 image
```

默认镜像名称为 `dj-console:local`。例如，在具备相应构建能力的机器上运行 `make -j8 image PLATFORM=linux/amd64 IMAGE=dj-console:amd64` 可生成 amd64 镜像。

**准备配置。** 在项目根目录创建以下目录，复制示例，然后将 `config/console.json` 中的地址、账号和密码替换为实际部署值。凭证加密密钥需要与状态数据库一起备份，后续启动继续使用同一份密钥。

```sh
umask 077
mkdir -p config
test -e config/console.json || cp console.example.json config/console.json
test -e config/credentials.key || openssl rand -out config/credentials.key 32
```

`postgres.endpoint` 和 `object_storage[].endpoint` 应填容器能访问的地址。Docker Desktop 上访问宿主机服务可以使用 `host.docker.internal`，同一 Docker 网络内可以使用服务名称。个人电脑或 CSI 使用单独的地址时，填写对应的 `client_endpoint`。

**准备 HTTPS 证书。** 将访问域名的证书和私钥放到 `config/tls.crt` 和 `config/tls.key`。本机首次测试也可使用 OpenSSL 生成一天有效的 localhost 证书。

```sh
openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
  -subj '/CN=localhost' -addext 'subjectAltName=DNS:localhost,IP:127.0.0.1' \
  -keyout config/tls.key -out config/tls.crt
```

**启动容器。** Metadata Server 容器与 Console 共享会话目录。挂载整个配置目录并保留写权限，管理员可以从页面保存并重新加载配置。

```sh
docker volume create djfs-sessions
docker run -d --name djfs-metadata \
  --mount type=volume,src=djfs-sessions,dst=/run/djfs \
  dj-console:local meta-server -mount-state-dir /run/djfs/mounts -max-open-conns 16
docker run -d --name dj-console \
  --mount type=volume,src=djfs-sessions,dst=/run/djfs \
  -p 127.0.0.1:19120:19120 \
  --mount "type=bind,src=$(pwd)/config,dst=/etc/juicefs-console" \
  dj-console:local -config /etc/juicefs-console/console.json -listen :19120 \
  -tls-cert /etc/juicefs-console/tls.crt -tls-key /etc/juicefs-console/tls.key \
  -mount-state-dir /run/djfs/mounts -external-meta-server
curl --cacert config/tls.crt https://localhost:19120/
```

打开 [本机 Console](https://localhost:19120/)，使用 `admin.username` 和 `admin.password` 登录。使用自签名证书时，浏览器需要信任该证书。需要从其他机器访问时，将 `-p` 绑定到对外提供服务的主机地址，并使用访问域名对应的证书。容器启动失败时，使用 `docker logs dj-console` 查看原因。

## HTTP API

在控制台登录后，打开导航中的「API 文档」即可通过 Swagger UI 查看和调用接口。文档使用当前服务提供的静态文件。Swagger UI 地址为 `/swagger/`，OpenAPI 3.0.3 文件位于 `/swagger/openapi.json`。

| 操作 | HTTP 接口 | 成功响应 |
| --- | --- | --- |
| 登录、读取当前账号、退出 | `POST /api/session`、`GET /api/session`、`DELETE /api/session` | 登录和读取返回账号，退出返回 204 |
| 创建或接入卷 | `POST /api/volumes` | `Mode: format` 返回 202 和任务地址，`Mode: attach` 在完成登记后返回 201 和连接地址 |
| 更新卷连接 | `PUT /api/volumes/{name}/connection` | 200 和操作记录编号 |
| 提交卷任务 | `POST /api/volumes/{name}/jobs` | 202，`Location` 指向任务详情 |
| 查询任务、下载任务文件 | `GET /api/jobs/{id}`、`GET /api/jobs/{id}/artifact` | 返回任务状态，成功的备份和诊断任务可下载文件 |
| 保存部署配置 | `PUT /api/config` | 提交 `Revision` 和 `Text`，版本冲突返回 409 |

远端程序使用 `POST /api/session` 提交管理员的 `Name`、`Password`，后续请求携带响应设置的 `jfs_session` Cookie。向 `POST /api/volumes` 发送以下 JSON 可创建文件系统。

```json
{"Mode":"format","Name":"team-data","Tenant":"team-alpha"}
```

`AccountMode` 省略时使用 `independent`，为卷创建独立的 PostgreSQL 挂载账号。指定 `"AccountMode":"shared"` 时，服务端使用部署中 `postgres.metadata` 的账号和密码。两种模式都自动生成卷的 `MetaURL`。独立账号可设置 `MountAccess`、`DirectoryQuota` 和 `PasswordTicket`。主账号使用其已有权限。通过 `GET /api/volume-defaults` 的 `AccountModes` 可以查询可选模式。

部署配置多个对象存储地址时，增加 `Endpoint` 字段，值取自 `GET /api/volume-defaults` 返回的 `Endpoints[].Endpoint`。收到 202 后，按响应头 `Location` 查询任务，直到 `State` 为 `succeeded` 或 `failed`。失败原因在 `Detail` 中。成功后可通过 `GET /api/volumes/{name}/mount-guide` 取得挂载信息。

任务请求中的 `Op` 决定可提交的参数。文件查询和数据库字段查询使用 POST 传递结构化参数。管理接口使用 `jfs_session` Cookie，错误响应使用 `{"error":"错误说明"}`。

## 部署配置

[console.example.json](console.example.json) 包含 PostgreSQL、对象存储、网页登录和状态表的配置示例。先在外部 PostgreSQL 准备业务数据库、Console 数据库以及对应账号，再填写外部 MinIO 或 RustFS 的访问地址和凭证。

部署文件中的相对路径以配置文件目录为基准。新部署为 `key_file` 生成 32 个随机字节并设置权限为 0600。两个 PostgreSQL 账号均在对应的 `password` 字段填写实际密码。

`postgres.endpoint` 只填写数据库服务地址和公共连接参数。Console 分别使用 `postgres.metadata` 和 `postgres.console` 中的数据库名及用户名生成完整连接地址。服务器使用 `endpoint`，直接连接数据库的客户端和 CSI 使用 `client_endpoint`。Token 挂载使用 Console 的 HTTPS 地址。如果同一地址在两侧均可访问，省略客户端地址即可。

- **状态数据库**。使用专属数据库和账号，在配置指定的表中按卷名保存连接、权限和加密凭证，每个卷一条记录。已销毁的静态卷保留地址标记，防止重新加载配置后再次出现。状态账号需要创建并独占该 schema；业务卷账号无需连接该数据库。每张状态表同时运行一个 Console。
- **对象存储**。在 `object_storage` 中按顺序填写一个或多个对象存储。每项直接填写 `endpoint`、`access_key` 和 `secret_key`，可选的 `name` 用作显示名称。地址示例为 `https://storage.example.com`。创建页面默认选中第一项，管理员可以选择其他项。Console 通过 MinIO 的 madmin-go 为每个卷签发独立的 AK/SK。JuiceFS format 使用卷凭据创建与卷同名的桶，完成后 Console 收回建桶权限。请为每个卷分配在该对象存储上唯一的桶名。升级时，将原 `access_key_env` 和 `secret_key_env` 指向的实际凭证分别填入新字段。
- **挂载权限**。选择独立账号建卷时可勾选「写入文件」和「管理目录配额」。默认允许读写文件，目录配额需要单独授权。只读挂载使用只读存储凭证。整卷容量、inode 上限和卷设置由 Console 管理账号修改。现有卷沿用创建时的权限。
- **独立密码**。使用部署指定的 PostgreSQL 和所选对象存储。Console 复用 `postgres.console` 的账号和连接设置，在同一 PostgreSQL 实例的业务数据库中创建挂载账号。该服务账号需要 PostgreSQL 的 `CREATEROLE`、业务数据库的 `CREATE`，以及可转授的 `CONNECT`。挂载账号获得数据库的 `CONNECT` 和专属 schema 的 `USAGE`。表由 Console 管理账号持有。在专用业务数据库检查其他业务 schema 和 `public` 的 `PUBLIC` 授权，新账号若能访问其他业务 schema，创建将终止。挂载使用的对象存储账号只能访问自己桶的卷前缀，写权限由建卷选项决定。在创建表单填写卷名后，可以查看生成的独立挂载密码；创建后可以在连接指南再次查看。Console 创建的卷名和租户名支持 3 至 40 个小写字母、数字或连字符，首尾须为字母或数字。接入已有卷时，卷名可使用 JuiceFS v1.4.2 支持的 3 至 63 个字符。
- **升级旧状态表**。升级前下载需要保留的备份和诊断包，完成进行中的恢复。首次启动将旧表中的卷登记和加密凭证迁移到新结构，清除旧任务、采样、备份、诊断包和恢复记录。迁移在一个 PostgreSQL 事务中完成。
- **从旧目录迁移**。停止旧服务，复制原有 `connections.key` 到配置指定的 `key_file`，将管理员密码填入配置文件。使用新二进制运行 `juicefs-console -config /etc/juicefs-console/console.json -djfs /usr/local/bin/djfs -import-state /var/lib/juicefs-console`，从旧目录的 `records.json` 导入卷登记和加密凭证。以正常参数启动并验证后归档旧目录。备份 PostgreSQL 与独立保存的加密密钥。

启动命令如下。

```sh
make -j8 build
bin/juicefs-console -config /etc/juicefs-console/console.json -djfs /usr/local/bin/djfs
```

默认地址为 <http://127.0.0.1:19120>。公网访问可以使用 HTTPS 反向代理，也可以设置 `-listen :8443 -tls-cert cert.pem -tls-key key.pem`。修改管理员账号或密码后重启服务，已有网页会话随之失效。

## 控制台导航

| 操作 | 使用方法 |
| --- | --- |
| 快速导航 | 使用 `Ctrl K` 或 `⌘ K` 搜索页面、卷名和租户。选定卷后还可搜索卷功能。方向键选择，回车打开，`Esc` 关闭。 |
| 搜索与排序 | 在输入框外按 `/` 聚焦当前页面搜索框。RPC 性能支持点击表头排序。目录和操作状态筛选仅针对当前页。 |
| 复制和查看 | 在挂载客户端或操作记录中选择当前页的多条记录，批量复制 SID 或任务 ID。筛选和翻页会移除隐藏的选择。使用「详情与诊断」查看客户端和文件锁。 |
| 配置 | JSON 编辑器提供行号、语法检查和格式化。在编辑器内按 `Ctrl S` 或 `⌘ S` 保存并重新加载。环境变量表提供启动参数示例。 |
| 外观 | 顶栏外观按钮循环切换跟随系统、浅色和深色。浏览器只保存主题选择。 |

- **配置文件**。查看部署 JSON，编辑后选择「保存并重新加载」。Console 校验配置和已有卷登记，通过后替换磁盘文件并应用。主机上的修改可以使用「从磁盘重新加载」。账号或密码变更后重新登录。已登录的管理员可以直接查看、修改部署文件中的密码和 AK/SK。
- **元数据 ER 图**。查看 JuiceFS 1.4.2 的 PostgreSQL 元数据模型。选择表可查看每个字段的类型、主键、用途和关联，支持按字段搜索并展开全图。图中同时展示当前配置的 Console 数据库、状态表及其指向卷 schema 的逻辑关联。点击状态表可查看卷名、连接和已销毁静态卷的地址标记。

## 管理文件系统

- 在「创建文件系统」接入已有卷，或者选择挂载账号权限，使用部署配置的 PostgreSQL 和对象存储初始化新卷。网页创建的卷自动保存到状态表。已有部署仍可使用可选的 `volumes` 登记静态卷。租户名称用于标记卷的归属。
- 在「概况」「目录」「配额」「挂载客户端」查看卷和挂载状态，管理目录、UID/GID、POSIX 权限、ACL 和配额。目录页支持上传、下载、移动、克隆和删除。上传同名文件可选择保留或替换。SDK 访问文件系统时使用服务进程的 POSIX 身份。
- 在「连接指南」查看当前卷的数据库地址、账号和密码，按执行位置复制挂载命令。个人电脑和 CSI 使用配置的公网或内网直连地址。服务器使用回环地址时，为 PostgreSQL 和对应的对象存储分别填写可达的 `client_endpoint`。客户端命令使用卷账号和原有 schema，通过 `--bucket` 或 CSI 的 `mountOptions` 选择同一个桶的访问地址。
- 在「卷变更」按起始版本采样五秒，查看 JuiceFS 记录的元数据操作。卷需启用变更日志。
- 在「备份与恢复」创建完整二进制备份或 JSON 备份。JSON 支持子目录和跳过回收站。备份和诊断包保存在本次运行的临时目录。请在服务重启前下载需要保留的文件。将 S3 卷恢复到独立元数据服务前，请先向另一个桶复制对象数据。配置完成前保持目标服务离线，恢复后使用新的 META-URL 挂载。
- 在「挂载客户端」选择会话查看详情。部署配置可在对应卷设置绝对路径 `local_mount`。服务核对挂载点、进程和卷 UUID 后，允许采样、预热、检查或清除缓存并生成诊断包。其他主机的原生挂载显示需要在客户端执行的 CLI 命令。
- 在「维护」修改对象存储凭证、管理存储分层、按 UUID 销毁卷，或者检查文件一致性、管理回收站、清理孤立对象、合并分片以及备份元数据。备份验证使用 CLI 将备份导入临时 Badger 目录并读取卷状态，需要 CLI 包含 Badger 驱动。元数据备份和对象内容需要分别保存。
- 在「监控记录」查看本次运行中最近七天内的 96 次容量采样。可配置 `-prometheus` 及 `JFS_CONSOLE_PROMETHEUS_TOKEN` 读取挂载客户端的速率与延迟。
- 销毁成功后，Console 清理为该卷签发的 MinIO 账号、PostgreSQL schema 和独立角色，然后移除卷连接。清理中断时保留卷连接和销毁记录。重启后，Console 核对原卷 UUID 和元数据状态，继续清理已销毁卷的资源。原卷仍然存在时，需要管理员重新确认销毁。顶部「操作记录」可按卷名查询本次运行的任务，包括已销毁的卷。每个卷同时执行一项管理任务。重启后任务、监控采样和恢复进度重新开始记录。

Console 的管理任务使用项目原有的 Go SDK 和配套 CLI。在 PostgreSQL 卷上执行这些任务时，Console 主机需要能够访问该卷的数据库和对象存储。使用 Token 挂载的客户端只需要访问 Console 的 HTTPS 地址和对应的对象存储。[Go SDK 文档](https://juicefs.com/docs/community/deployment/go_sdk/) · [CLI 文档](https://juicefs.com/docs/community/command_reference/)

## 代码结构

| 目录 | 职责 |
| --- | --- |
| `frontend/src` | Vue 3 页面。卷管理、部署配置和 ER 图分别维护。共享组件处理表单、弹窗和表格，`api.js` 负责 HTTP 请求。 |
| `internal/console` | HTTP 路由、会话、卷登记、创建和重试、后台任务、监控记录与恢复。卷登记和任务状态在同一次写入中保存。 |
| `internal/filesystem`、`internal/deployment` | 卷连接模型和校验、部署配置解析、服务地址选择和配置文件更新。 |
| `internal/jfsclient` | 调用官方 Go SDK 与 CLI。SDK 子进程按卷建立会话，处理目录、文件、权限、配额和会话查询。CLI 执行初始化、备份、恢复和维护。 |
| `internal/postgres` | PostgreSQL 连接和凭证校验。`statestore` 保存 Console 自身的数据，`pgschema` 分配卷 schema、创建挂载账号并检查权限。 |
| `internal/storageiam`、`internal/metrics` | 分别负责卷的对象存储凭据与权限，以及 Prometheus 查询。 |
| `juicefs/` | 固定 v1.4.2 源码与校验和的构建脚本、上游补丁、挂载 RPC 客户端、Metadata Server、PostgreSQL 连接池和协议测试。 |
| `web/dist` | Vite 构建的静态资源，随 Go 程序一起分发。 |

增加卷操作时，在对应 Vue 页面定义表单，在 Go 业务层校验请求并登记任务。目录、权限、文件内容和 JuiceFS 元数据的操作通过 `internal/jfsclient` 调用。直接使用 PostgreSQL 驱动的代码集中在 `internal/postgres`。前端由 Vue 模板渲染接口数据，页面切换时取消先前的读取请求。

## 验证

PR 运行前端、Console 和 djfs 单元测试、压测工具的客户端版本回归、Chrome 监控分页和 Linux FUSE 恢复测试。CI 为连接池和 ACL 用例提供 PostgreSQL。FUSE 恢复用例使用独立的 PostgreSQL、MinIO 和两个真实挂载，分别检查 Console 重启和 Metadata Server 会话失效。Release 构建及产物见[下载发布版本](#下载发布版本)。

PR 的 Chrome 回归使用临时 PostgreSQL 数据库和测试卷。构建前端、Console 和 djfs 后，使用 `JUICEFS_BROWSER_SMOKE=review python3 -Bu tests/smoke.py` 验证登录、卷导航、配置保存、挂载指南、文件操作、备份、配额、监控和 ER 图。使用 `JUICEFS_BROWSER_SMOKE=1 python3 -Bu tests/smoke.py` 验证从接入卷到销毁卷的完整操作。Linux 环境另执行 `python3 -Bu tests/rpc_monitor.py`，通过两个 FUSE 挂载验证活跃数量、撤销确认和会话恢复。卸载测试卷后，浏览器执行 Token 轮换与撤销，服务重启后再次检查凭证状态。使用系统安装的 Chrome 时，设置 `CHROME_CHANNEL=chrome`。

本地执行 `make test` 前，可将 `DJFS_POOL_TEST_DSN` 指向有建 schema 权限的独立 PostgreSQL 测试库。使用测试账号运行 `python3 -B tests/rpc_recovery.py`，需要预先构建两个程序，并准备 Linux FUSE、`pg_config`、OpenSSL 和 `MINIO_BIN`。

```sh
make -j8 test
make -j8 smoke
make -j8 smoke-ui
make -j8 smoke-lifecycle
```

镜像构建完成后，在项目根目录执行 `bash tests/container.sh dj-console:local`。测试会启动独立的 PostgreSQL，检查 HTTPS、Vue 页面资源、管理员登录、`djfs` 和状态表，并在结束时清理测试容器。在 GitHub Actions 中手动运行 **Verify Console image** 可分别验证 Linux amd64 和 arm64。

集成测试使用支持 Badger 的配套 `djfs` 客户端，以及本机 PostgreSQL 的 `initdb`、`postgres` 和 `psql`。使用普通系统账号执行，测试会创建临时 PostgreSQL 实例和卷。可以通过 `PG_BINDIR` 指定 PostgreSQL 工具目录，通过 `DJFS_CLI` 指定配套客户端。

浏览器测试使用 Playwright 驱动 Chromium。运行 `make -j8 frontend` 安装前端依赖后，在 `frontend` 目录执行 `npx playwright install chromium`，或设置 `CHROME_CHANNEL=chrome` 使用已安装的 Chrome。测试在临时卷中通过网页接入文件系统、写入和下载文件、重命名、保存配置并查看 ER 图。可设置 `JUICEFS_PREVIOUS_BIN` 让 API 集成测试使用旧程序创建数据，再用当前程序验证卷登记迁移和临时记录清理。

### CLI 与 SDK 功能入口

「CLI 工具」读取部署主机上 `djfs` 的版本、命令和帮助。选择命令可进入对应的管理页面，也可以按该版本的全部参数生成 POSIX shell 或 PowerShell 命令。服务端任务使用表单参数。客户端命令在指定终端执行。

| 操作 | 页面与执行位置 |
| --- | --- |
| format、config、status、quota、tier、destroy | 创建文件系统、概况、配额和维护。配额支持目录、UID 和 GID。 |
| dump、load、restore、gc、fsck、changelog | 备份与恢复、维护和卷变更。数据由 `djfs` 处理。 |
| rmr、clone、summary、info | 目录页提供递归删除、克隆、统计和 SDK 用量查询。「挂载客户端」提供 CLI 的路径内部信息。 |
| mount、umount、stats、profile、debug、warmup、bench、compact | 在服务器配置中登记卷的绝对路径 local_mount，准备空目录，即可从 CLI 工具执行挂载。选择本机挂载会话可运行诊断、压测、分片合并或卸载。其他主机使用连接指南和终端命令。 |
| gateway、webdav | 在 CLI 工具中启动或停止所选卷的服务。服务监听 Console 主机的回环地址，账号和密码在服务运行时显示。Console 退出时关闭这些服务。功能随实际安装的 CLI 构建变化。 |
| sync、objbench、version | 在 CLI 工具中同步两个已登记卷的目录、测试当前卷的对象读写、查看版本。直接测试 S3 桶需要桶级凭证；使用专属前缀凭证的卷可测试 JuiceFS 对象接口。 |
| Go SDK 文件操作 | 在「目录 → 文件工具」选择属性、用量、硬链接、符号链接、扩展属性、时间、所有者、空目录、文件长度、追加或按字节位置读写。二进制内容支持 Base64。完整文件使用上传、下载。 |
| Go SDK 客户端 | 文件工具提供当前 SDK 会话指标，以及 Console 主机的缓存预热、检查和清除。该缓存由本次 Console 进程管理。目录配额、挂载会话和 POSIX 权限也可通过原有页面管理。 |

归档取回调用 S3 的 RestoreObject。对象需要处于可取回的归档状态，存储服务需支持对应的 storage class，卷凭证需具有该对象的 s3:RestoreObject 权限。Console 将对象存储返回的错误显示在操作记录中。

Go SDK 的文件句柄、io/fs 适配器和调用会话由服务端管理。SDK 升级时，单元测试检查 Client 和 File 的公开方法是否发生变化。浏览器测试将命令选择器与对应功能入口逐项核对。Linux 主机可使用 `JUICEFS_TEST_NATIVE=1 make -j8 smoke`，在临时数据库和独立挂载点验证 FUSE 操作。此测试需要可用的 /dev/fuse、fusermount 和编译了对应驱动的 `djfs`。
