# JuiceFS 管理控制台

通过 Web 管理 JuiceFS 社区版文件系统。控制台使用一个部署时指定的超级管理员账号。Go SDK 处理目录、权限、配额和挂载客户端查询，JuiceFS CLI 处理卷初始化、备份、恢复、一致性检查和垃圾回收。运行控制台无需 FUSE。

## 从源码构建

需要 Go 1.25.10 或更新版本、C 编译器、Node.js 22.12 或更新版本、npm、Make、Python 3.8 或更新版本和 patch。

```sh
make -j8 build
```

执行一次 `make` 会生成 `bin/juicefs-console` 和 `bin/juicefs`。前端页面编入 Console，挂载客户端和服务端的元数据处理程序共同编入 JuiceFS v1.4.2。构建脚本校验上游模块的校验和。部署时将两个制品放在同一目录，或使用 `-juicefs` 指定配套 CLI 的路径。

## 使用卷 Token 挂载

在 Console 中打开 PostgreSQL 和 S3 卷的「挂载连接」，下载 Token 文件。在挂载主机上安装本项目编译的 `juicefs` 和 FUSE，信任 Console 的 HTTPS 证书，执行页面提供的命令。以下命令挂载名为 `demo-volume` 的卷。

```sh
chmod 600 ./demo-volume.token
./juicefs mount --token-file ./demo-volume.token djfs://console.example.com/demo-volume /mnt/demo
```

管理员也可以通过 `POST /api/volumes/{name}/mount-token` 获取 `Token` 和 `URL`，请求使用管理员会话 Cookie。相同卷重复获取的 Token 相同。签发使用 Console 的 32 字节密钥、卷名、元数据库地址和卷 UUID。重新格式化产生新的 UUID 后，需要重新获取 Token。`DJFS_TOKEN_FILE` 可以指定 Token 文件路径。

挂载主机通过 HTTPS 向 Console 发送带有 Bearer Token 的元数据操作。每次挂载使用独立会话。Console 使用配套 CLI 的私有子进程，通过 JuiceFS v1.4.2 的 PostgreSQL 驱动执行原生事务。数据库账号留在服务端。挂载要求现有卷具备 v1.4.2 所需的表，挂载时只检查表是否存在。当前 RPC 地址需要 Console 的 TLS 监听端口。

文件数据由客户端使用卷原有的 `s3` 或 `minio` 驱动直接读写。单个存储桶和使用 `--shards` 创建的卷都支持 Token 挂载。对于分片卷，客户端按 JuiceFS 的规则选择存储桶。每个存储桶单独缓存 STS 凭证，并发请求共享该缓存。客户端签名时检查有效期，在到期前约一分钟使用同一个卷 Token 向 Console 申请新凭证。

Console 使用 `object_storage` 中对应服务的账号调用 STS AssumeRole，将每份凭证限制在指定存储桶内的卷对象前缀。卷格式中的服务地址需要与部署配置相符，配置了 `client_endpoint` 时，挂载主机使用该地址访问对象。只读挂载获得只读 STS 凭证。`--check-storage` 在只读挂载时检查每个存储桶内卷前缀的读取权限。只接入现有卷时，Console 可使用卷登记的数据库账号，并省略用于创建新卷的 `postgres.metadata`。默认挂载指南提供 Token 命令。需要原生 PostgreSQL 连接信息和 CSI 配置的管理员可在挂载连接页面查看原生连接指南。

支持 AssumeRole 的 MinIO 使用原有 `object_storage[].endpoint`。独立 STS 服务可在对应的 `object_storage` 项中配置 `sts`。以下示例使用 AWS 区域服务。

```json
{"endpoint":"https://sts.eu-west-1.amazonaws.com","region":"eu-west-1","role_arn":"arn:aws:iam::123456789012:role/juicefs-mount"}
```

Console 重启后，挂载客户端使用原卷 Token 和会话 ID 自动连接原 JuiceFS 工作进程。该进程持有 PostgreSQL 会话、打开的文件和文件锁。重启期间尚未发出的请求会等待连接恢复。已经发出、执行结果未知的修改会向调用方返回 `EIO`。单个元数据 RPC 的请求体上限为 64 MiB，超过上限会返回 `E2BIG`。文件内容直接通过 S3 传输。

恢复需要原工作进程仍在运行、卷连接和签发密钥有效，并且新 Console 可以读取同一个私有目录。目录由 `-mount-state-dir` 指定，要求服务账号拥有该目录且权限为 `0700`。默认目录位于系统临时目录，名称由服务账号和配置文件路径确定。工作进程在最后一个客户端请求结束后保留会话 90 秒。会话到期或工作进程退出时，原挂载的后续元数据请求会返回 `ESTALE`，此时需要重新挂载。更新前已由旧版本创建的挂载需要重新挂载一次。

直接重启 Console 进程时，配套工作进程可以独立运行。对于 Docker 或停止服务时会终止整组进程的 systemd 部署，将 `juicefs-console mount-worker-launcher -mount-state-dir <目录>` 作为独立服务运行。Console 使用相同目录并指定 `-external-mount-workers`。两个服务使用同一 Unix 用户，并能通过同一路径访问该目录。

通过 `djfs://` 可以挂载文件系统、读取指标、查询会话和配额、读取已启用的卷变更日志，以及导出已移除密钥的 JSON 或原生二进制元数据备份。二进制备份可使用原版 JuiceFS 的 `load --binary` 恢复。格式化、销毁、恢复、修改卷配置和保留原始密钥的备份使用 Console 管理功能或原生元数据连接。

`make test` 包含 STS 刷新测试。`make smoke-rpc` 使用临时 PostgreSQL、MinIO 和两个 Linux FUSE 挂载点验证单桶 S3 卷和分片 MinIO 卷的文件操作、会话、指标、备份及数据库表结构。重启测试在同一文件描述符上检查读写、已删除文件和两种文件锁。运行测试需要 `pg_config`、`minio`、`openssl` 和 FUSE 挂载权限。可以使用 `MINIO_BIN` 指定支持 S3 和 STS 的 MinIO 服务端。将 `JUICEFS_UPSTREAM_CLI` 设为原版 v1.4.2 程序的绝对路径，可附加验证原版与 RPC 挂载之间的双向读写。设置 `DJFS_TEST_CLIENT_IMAGE` 可以在具备 Python 和 FUSE 的容器中运行客户端。设置 `DJFS_TEST_CONSOLE_IMAGE` 时，分片卷测试会启动两个独立容器，分别运行 Console 和工作进程。

## 使用 Docker 部署

在项目根目录执行以下命令。Docker 会从源码构建 Console，并将配套的 JuiceFS v1.4.2 CLI 编入运行镜像。支持 Linux amd64 和 arm64。PostgreSQL 和对象存储由外部服务提供。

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

**启动容器。** 工作进程容器与 Console 共享会话目录。挂载整个配置目录并保留写权限，管理员可以从页面保存并重新加载配置。

```sh
docker volume create djfs-sessions
docker run -d --name djfs-workers \
  --mount type=volume,src=djfs-sessions,dst=/run/djfs \
  dj-console:local mount-worker-launcher -mount-state-dir /run/djfs/mounts
docker run -d --name dj-console \
  --mount type=volume,src=djfs-sessions,dst=/run/djfs \
  -p 127.0.0.1:19120:19120 \
  --mount "type=bind,src=$(pwd)/config,dst=/etc/juicefs-console" \
  dj-console:local -config /etc/juicefs-console/console.json -listen :19120 \
  -tls-cert /etc/juicefs-console/tls.crt -tls-key /etc/juicefs-console/tls.key \
  -mount-state-dir /run/djfs/mounts -external-mount-workers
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
- **从旧目录迁移**。停止旧服务，复制原有 `connections.key` 到配置指定的 `key_file`，将管理员密码填入配置文件。使用新二进制运行 `juicefs-console -config /etc/juicefs-console/console.json -juicefs /usr/local/bin/juicefs -import-state /var/lib/juicefs-console`，从旧目录的 `records.json` 导入卷登记和加密凭证。以正常参数启动并验证后归档旧目录。备份 PostgreSQL 与独立保存的加密密钥。

启动命令如下。

```sh
make -j8 build
bin/juicefs-console -config /etc/juicefs-console/console.json -juicefs /usr/local/bin/juicefs
```

默认地址为 <http://127.0.0.1:19120>。公网访问可以使用 HTTPS 反向代理，也可以设置 `-listen :8443 -tls-cert cert.pem -tls-key key.pem`。修改管理员账号或密码后重启服务，已有网页会话随之失效。

## 控制台导航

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
- 销毁成功后，Console 自动移除该卷的连接并刷新文件系统列表。销毁失败时保留连接。顶部「操作记录」可按卷名查询本次运行的任务，包括已销毁的卷。每个卷同时执行一项管理任务。重启后任务、监控采样和恢复进度重新开始记录。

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
| `juicefs/` | 固定 v1.4.2 源码与校验和的构建脚本、上游补丁、挂载 RPC 客户端、原生 PostgreSQL 工作进程和协议测试。 |
| `web/dist` | Vite 构建的静态资源，随 Go 程序一起分发。 |

增加卷操作时，在对应 Vue 页面定义表单，在 Go 业务层校验请求并登记任务。目录、权限、文件内容和 JuiceFS 元数据的操作通过 `internal/jfsclient` 调用。直接使用 PostgreSQL 驱动的代码集中在 `internal/postgres`。前端由 Vue 模板渲染接口数据，页面切换时取消先前的读取请求。

## 验证

```sh
make -j8 test
make -j8 smoke
make -j8 smoke-ui
```

镜像构建完成后，在项目根目录执行 `bash tests/container.sh dj-console:local`。测试会启动独立的 PostgreSQL，检查 HTTPS、Vue 页面资源、管理员登录、JuiceFS CLI 和状态表，并在结束时清理测试容器。在 GitHub Actions 中手动运行 **Verify Console image** 可分别验证 Linux amd64 和 arm64。

集成测试使用支持 Badger 的官方 JuiceFS CLI，以及本机 PostgreSQL 的 `initdb`、`postgres` 和 `psql`。使用普通系统账号执行，测试会创建临时 PostgreSQL 实例和卷。可以通过 `PG_BINDIR` 指定 PostgreSQL 工具目录，通过 `JUICEFS_CLI` 指定 CLI。

浏览器测试使用 Playwright 驱动 Chromium。运行 `make -j8 frontend` 安装前端依赖后，在 `frontend` 目录执行 `npx playwright install chromium`，或设置 `CHROME_CHANNEL=chrome` 使用已安装的 Chrome。测试在临时卷中通过网页接入文件系统、写入和下载文件、重命名、保存配置并查看 ER 图。可设置 `JUICEFS_PREVIOUS_BIN` 让 API 集成测试使用旧程序创建数据，再用当前程序验证卷登记迁移和临时记录清理。

### CLI 与 SDK 功能入口

「CLI 工具」读取部署主机上 JuiceFS 二进制的版本、命令和帮助。选择命令可进入对应的管理页面，也可以按该版本的全部参数生成 POSIX shell 或 PowerShell 命令。服务端任务使用表单参数。客户端命令在指定终端执行。

| 操作 | 页面与执行位置 |
| --- | --- |
| format、config、status、quota、tier、destroy | 创建文件系统、概况、配额和维护。配额支持目录、UID 和 GID。 |
| dump、load、restore、gc、fsck、changelog | 备份与恢复、维护和卷变更。数据由 JuiceFS CLI 处理。 |
| rmr、clone、summary、info | 目录页提供递归删除、克隆、统计和 SDK 用量查询。「挂载客户端」提供 CLI 的路径内部信息。 |
| mount、umount、stats、profile、debug、warmup、bench、compact | 在服务器配置中登记卷的绝对路径 local_mount，准备空目录，即可从 CLI 工具执行挂载。选择本机挂载会话可运行诊断、压测、分片合并或卸载。其他主机使用连接指南和终端命令。 |
| gateway、webdav | 在 CLI 工具中启动或停止所选卷的服务。服务监听 Console 主机的回环地址，账号和密码在服务运行时显示。Console 退出时关闭这些服务。功能随实际安装的 CLI 构建变化。 |
| sync、objbench、version | 在 CLI 工具中同步两个已登记卷的目录、测试当前卷的对象读写、查看版本。直接测试 S3 桶需要桶级凭证；使用专属前缀凭证的卷可测试 JuiceFS 对象接口。 |
| Go SDK 文件操作 | 在「目录 → 文件工具」选择属性、用量、硬链接、符号链接、扩展属性、时间、所有者、空目录、文件长度、追加或按字节位置读写。二进制内容支持 Base64。完整文件使用上传、下载。 |
| Go SDK 客户端 | 文件工具提供当前 SDK 会话指标，以及 Console 主机的缓存预热、检查和清除。该缓存由本次 Console 进程管理。目录配额、挂载会话和 POSIX 权限也可通过原有页面管理。 |

归档取回调用 S3 的 RestoreObject。对象需要处于可取回的归档状态，存储服务需支持对应的 storage class，卷凭证需具有该对象的 s3:RestoreObject 权限。Console 将对象存储返回的错误显示在操作记录中。

Go SDK 的文件句柄、io/fs 适配器和调用会话由服务端管理。SDK 升级时，单元测试检查 Client 和 File 的公开方法是否发生变化。浏览器测试将命令选择器与对应功能入口逐项核对。Linux 主机可使用 `JUICEFS_TEST_NATIVE=1 make -j8 smoke`，在临时数据库和独立挂载点验证 FUSE 操作。此测试需要可用的 /dev/fuse、fusermount 和编译了对应驱动的 JuiceFS CLI。
