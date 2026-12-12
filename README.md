# OPC UA AI Studio

当前发布目标：v1.1.7（SSH 本机转发访问、Controller 锁竞争修复、SQLite v1.6.0 批量写入性能验收）。参见 [发布说明](docs/releases/v1.1.7.md)。

参考 [S7 AI Studio](https://gitee.com/sun_xuanqi/s7_ai_studio) 创建的独立 OPC UA 调试工具，提供 Windows 桌面版和 Linux Web 版。当前源码版本为 `1.1.7`，正式安装包以 GitHub Releases 为准。

Windows 发行包包括桌面程序单文件 `OPCUAAIStudio-<版本>-Windows-x64.exe`、命令行工具包 `opcua-tools-<版本>-Windows-x64.zip`（opcua-cli 与 opcua-sim），以及包含全部文件的 `OPCUAAIStudio-<版本>-Windows-x64.zip`（程序内更新使用）。Linux Web 包按 CPU 架构下载。[Gitee Releases（镜像发布页，同步状态以页面为准）](https://gitee.com/xiaolengwangwang/opcua_ai_studio/releases) · [GitHub Release v1.1.7（正式下载源）](https://github.com/xiaolengWangWang/opcua-ai-studio/releases/tag/v1.1.7) · [v1.1.7 版本说明](docs/releases/v1.1.7.md) · [v1.1.6 历史版本说明](docs/releases/v1.1.6.md) · [v1.1.2 版本说明](docs/releases/v1.1.2.md) · [v1.0.0 版本说明](docs/releases/v1.0.0.md) · [历史 v0.8.2 版本说明](docs/releases/v0.8.2.md)

## Linux Web（含银河麒麟）

Linux 版将网页、OPC UA 服务和 SQLite 打包进单个可执行文件。目标机无需安装 Go、Node.js、Docker 或数据库服务。有桌面时程序会尝试打开系统默认浏览器，终端始终会显示访问地址。

运行 `uname -m`，按结果选择对应的 `OPCUAAIStudio-<版本>-linux-<架构>.tar.gz`。

| `uname -m` | 下载包架构 | 常见平台 |
| --- | --- | --- |
| `x86_64` | `amd64` | Intel、AMD、海光、兆芯 |
| `aarch64` | `arm64` | 飞腾、鲲鹏等 ARM64 平台 |
| `loongarch64` | `loong64` | 龙芯 LoongArch64，要求 Linux 内核 5.19 或更新 |

银河麒麟各版本支持的架构和内核取决于所选发行版。龙芯包的内核要求来自 Go 工具链。[银河麒麟 V10 产品白皮书](https://kylinos.cn/upload/product/20240708/e6c3ae870f13e3eab25d82399d8b9007.pdf) · [Go 对 Linux 的内核要求](https://go.dev/wiki/Linux)

以下命令使用 `amd64` 包。

```bash
tar -xzf OPCUAAIStudio-1.1.7-linux-amd64.tar.gz
cd OPCUAAIStudio-1.1.7-linux-amd64
./opcua-ai-studio
```

浏览器访问 `http://127.0.0.1:8787/`。Web 版与 Windows 桌面版采用统一的紧凑调试布局：顶部连接栏、单一数据工作区、常驻的数据结果/节点浏览/运行日志标签、批量读取参数条和全宽点位表格；全量读取、本机演示、连接安全认证、证书配置、端点发现和主题选择收进「工具与设置」菜单。工具菜单支持点击外部区域或按 Escape 关闭。Web 版支持六种柔色主题，并在浏览器本地记忆选择。首次使用可在菜单中启动演示，读取 `ns=2;s=Counter`（初始值为 42）。网页支持端点发现、匿名或用户名认证、安全连接、节点浏览、批量读取、全量读取、自动刷新、写入确认与读回、运行日志。安全连接可在网页中输入 PEM 格式的客户端证书、未加密 RSA 私钥和可信服务器证书。

服务只监听 `127.0.0.1`。默认使用 `8787` 端口；如果被占用，程序会从该端口开始递增尝试，最多尝试 100 个连续端口（例如 `8787` 被占用时尝试 `8788`）。可用以下命令指定起始端口，或由系统自动分配：

```bash
./opcua-ai-studio -port 9000
./opcua-ai-studio -port 0
```

指定端口冲突时同样自动向后尝试；`-port 0` 则只调用一次系统动态端口分配。启动信息会分别显示请求端口、实际端口和浏览器访问地址，后续访问及 SSH 转发均以实际端口为准。无桌面时可用 `./opcua-ai-studio -no-browser` 启动；例如服务实际端口为 `9001` 时，从自己的电脑执行 `ssh -N -L 8787:127.0.0.1:9001 用户名@服务器`，再在本机浏览器访问 `http://127.0.0.1:8787/`。按 `Ctrl+C` 结束服务。记录默认写入 `$XDG_CONFIG_HOME/OPCUAAIStudio/records`，未设置时为 `~/.config/OPCUAAIStudio/records`，可用 `-record-dir` 修改。

从源码打包时，在 Linux 或 Windows 的 Git Bash 中运行 `bash build/linux.sh`。输出位于 `dist/linux/`，每个归档附带 SHA-256 校验文件。也可以指定版本和架构，例如 `bash build/linux.sh 1.1.7 arm64`。打包需要 Go 和 GNU tar。

## Windows 桌面

构建后的 `OPCUAAIStudio.exe` 可直接运行，无需安装 Go。Windows 桌面版采用单一「调试」工作区：顶部连接栏、单点/批量快速切换、全宽点位数据区；全量读取、节点浏览、通讯日志和 AI 诊断通过菜单或独立弹窗打开。批量类型、数量、间隔、读取/轮询操作压缩为同一行；结果表表头固定，按质量着色（GOOD 绿、BAD 红、UNCERTAIN 橙），可写点位蓝色标出。支持六种主题：工业蓝（跟随系统）、雾霭蓝、鼠尾草绿、暖砂米色、淡雅薰衣草、柔夜石墨；通过“主题”菜单即时切换并记忆选择。连接、安全设置、单点验证、清单轮询、搜索、自动刷新、写入等高频操作保留在工作区，导入导出、扫描、记录、基准点位和更新等低频功能在菜单中。

程序启动后在后台检查 Gitee（失败时改用 GitHub）的最新版本，发现新版本时连接栏右侧显示“新版本”按钮，也可点击菜单“帮助 › 检查更新”手动检查。在独立发布签名验证完成前，只提供正式发布页手动更新，不执行自动安装。

1. 点击菜单“连接 › 启动本机演示”，读取 `ns=2;s=Counter`，初值为 Int32 42。
2. 在结果表点击 `ns=2;s=Counter` 的值，弹出“写入点位”对话框；输入 123，勾选“允许写入”，点击“写入并读回”。
3. 查看 `CONFIRMED` 和独立读回“一致”。
4. 菜单“工具 › 节点浏览”打开节点浏览弹窗，从 `i=85` 浏览 Objects，进入演示命名空间；点击变量追加到清单并填入单点输入。
5. 点击“全量读取”，演示父节点 `ns=2;i=85` 包含九个变量，其中三个为中文点位（如 `ns=2;s=热力站.一次供水温度`）；可停止并保留部分结果。
6. 单点验证 `ns=2;s=Missing`，得到 BAD，同时保留其他 GOOD 点；筛选并导出 CSV。
7. 节点浏览弹窗勾选“选择”列可多选或全选节点，点击“读取选中节点”一起读取。
8. “导出属性表”生成 viSCADA 设备类属性表（全部 / 仅 GOOD / 仅控制点位），填写属性标识、属性名称、读写模式和数据类型；“导入属性表验证”按属性标识读取并筛选 GOOD、BAD、不存在、可写点。
9. 菜单“连接 › 连接数测试”逐个建立会话，测出服务器同时接受的会话数后全部关闭。
10. 筛选“含中文”只显示 NodeID 含中文的点位；“导出属性表”可选“仅含中文点位”。
11. 结果区输入关键字模糊搜索（多个关键字空格分隔）或精确搜索，“导出 CSV”和“导出属性表”按当前筛选和搜索导出；“视图”切换树状，按浏览路径或 NodeID 层级查看数据。
12. 单点验证输入 viSCADA 属性标识（如 `2::s::Counter::DINT`），查看属性标识校验和建议属性标识；读数正常后“设为基准点位”，此后每次连接自动检测。
13. 节点浏览弹窗“搜索节点”在父节点下按名称或 NodeID 查找节点，结果可勾选读取。
14. 结果区点击表头排序，勾选“自动刷新”按间隔原位更新结果中的全部点位（刚变化的值以蓝色标出）；顶部“收起参数”按钮折叠采集参数，让数据区占满窗口。
15. 菜单“工具 › 通讯与日志”打开诊断弹窗，按全部 / 异常 / READ / WRITE / BROWSE 筛选、按 NodeID 搜索请求记录，选中一条查看全部目标和结果，统计响应耗时，可导出 CSV。
16. 不常用的操作收在菜单栏（文件 / 连接 / 读取 / 视图 / 帮助）；“视图”可切换表格、树状、卡片和趋势；在任一视图选中可写点位，点击结果栏“写入”直接写入并读回。
17. 全量读取、浏览和搜索节点的父节点可只填命名空间，如 `ns=2`，也可从下拉列表选择服务器的命名空间或最近用过的父节点；“文件 › 新建窗口”可同时打开多个窗口连接不同服务器。
18. 趋势视图按 10 分钟到 24 小时的时间范围绘制，数据来自记录数据库（压缩保存，重启后仍在）；点击一张图放大查看并复制数据。
19. 连接栏的时钟按钮（或“连接 › 连接记录”）列出以前的连接：地址、安全、账号、结果、服务器与时长，可一键填入或重连，并查看该次连接的日志与报文。
20. 统计行前的“?”按钮说明 GOOD、BAD、不存在、可写等计数的含义与处理办法。

单点验证使用独立输入，结果选择不覆盖批量清单。全量读取按 50,000 点设计（上限 60,000 个变量、100,000 个节点）：浏览一次请求多个节点，读取首批 100 点、响应快时加大到每批 5,000 点，单条消息控制在约 0.5 MB，服务器拒绝或超时自动减半，可随时停止。读取同时取得数据类型和读写权限，“读写”列和“可写（控制点位）”筛选标出控制点位。导入、导出和 CSV 在后台运行并显示进度，可随时取消；结果表按需渲染，50,000 点时仍可流畅查看。原始质量 GOOD/BAD/UNCERTAIN 与请求、解析、类型错误分别记录；未收到 DataValue 的质量为 UNKNOWN。CSV 保存冻结快照，包括范围、任务 ID 和完整性，兼容中文并保护 64 位标量整数。完整离线说明见 [操作手册](assets/help/points.md)，也可在程序中点击菜单“帮助 › 操作手册”。

连接现场服务器时在连接栏填写地址（如 `192.168.1.10`）和端口（如 `4840`），或通过“连接 › 搜索服务器”扫描本机网段的常用 OPC UA 端口（4840、4841、4862、4890、48010、49320、53530、62541），点选找到的服务器。菜单“连接 › 连接设置”打开安全设置：“发现端点”列出服务器提供的策略和认证方式，点选一个即填入安全策略和模式。常用连接可用菜单“连接 › 保存连接配置”保存（不保存密码），连接后“连接 › 服务器信息”显示产品、版本、状态、命名空间、会话诊断和已连接客户端。支持匿名和用户名认证；加密连接须提供客户端证书、RSA 私钥及可信服务器证书，服务器证书按完整 DER 内容固定比对，不自动降级。

读取默认 Auto 自动识别类型；写入须明确选择数据类型。一行一个 NodeID，字符串标识保留大小写、空格和逗号，可以包含中文；中文输入法输入的全角 `＝`、`；`（如 `ns＝2；s＝热力站.温度`）自动转换为半角，标识本身保持不变。数组写入设置元素数量，并使用 JSON，例如 `[1,2,3]`。String 支持中文；ByteString 输入十六进制；DateTime 使用 RFC3339，例如 `2026-10-13T08:00:00Z`。

默认只读，每次 GUI 写入都需要确认，并绑定当前连接；连接变化后旧确认失效。`UNKNOWN` 表示最终状态未知，不自动重发；服务端确认与读回一致分别显示。连接栏分别填写“地址”和“端口”（默认 `4840`），地址下拉保存最近 10 个连接，粘贴完整 `opc.tcp://` 地址自动拆分；安全、账号、证书在齿轮按钮打开的“连接设置”中。“搜索服务器”默认只搜本机所在网段，跳过 VPN、代理隧道等虚拟网卡并限速，也可指定 IP 或网段。“断线自动重连”默认开启：服务器断开或连续 2 次无响应（心跳每 5 秒）时按 2–30 秒间隔重连，保留结果并恢复轮询；重连后须重新勾选“允许写入”。

连接输入和点位保存为独立首选项，密码、API Key、写入值和“允许写入”不保存。SQLite 记录位于 `%AppData%\OPCUAAIStudio\records`，新记录写入按日或大小轮转的 SQLite 事件库；正常关闭等待记录排空并释放演示端口。记录内容是服务级请求与结果（批量请求保存全部点位，压缩存储）、运行日志、连接记录和趋势样本，不记录原始线缆字节。应用日志位于 `%AppData%\OPCUAAIStudio\app.log`。

连接过程按 SDK 操作记录端点发现（`GET_ENDPOINTS`）、会话建立（`CONNECT`）和断开（`DISCONNECT`）。桌面版在“通讯与日志”中选择“连接”可查看单次请求详情；Web 版在日志页查看。新事件库以 `events` 保存请求、结果、耗时和日志摘要，载荷保存在 `event_payloads`，跨分卷可按会话 UID 关联。请求和结果使用相同的连接 ID、请求 ID。安全通道和会话握手由 SDK 整体计时，证书以 SHA-256 指纹表示。

SQLite v1.6.0 写入采用单写线程、4096 条有界队列、每批最多 100 条或每 150 ms 刷新。队列满时执行阻塞式背压，等待写入线程腾出空间，不因队列暂时饱和而静默丢弃记录。正常运行时应以 `Dropped=0` 为验收条件；若数据库发生持续写入故障或记录器已关闭，新记录无法继续接收，会计入拒收计数并通过记录健康状态和关闭错误暴露。已接收但提交失败的批次会保留故障证据，不会把提交结果未知的批次自动重放。背压可避免队列满导致的静默丢弃，但不能替代磁盘空间、权限和断电保护。

AI 诊断沿用 DeepSeek 客户端。填入 API Key 或设置 `DEEPSEEK_API_KEY`，冻结并预览证据后点击分析，将预览的 Endpoint、节点值和状态发送到 DeepSeek。AI 仅生成解释，不执行设备操作。模型名称可修改，默认沿用参考项目配置；AI 网络调用不属于本机演示测试。

## CLI 与模拟器

使用 `go.mod` 指定的 Go 工具链：

```powershell
go build -o bin/opcua-cli.exe ./cmd/opcua-cli
go build -o bin/opcua-sim.exe ./cmd/opcua-sim
```

第一个终端启动演示：

```powershell
.\bin\opcua-sim.exe -endpoint opc.tcp://127.0.0.1:4840
```

压测时加 `-tags 50000`，在 `ns=3;s=Load` 下生成 500 个站点文件夹、共 50,000 个 Double 点：每 10 个有 1 个可写，每 50 个有 1 个返回 BadNoCommunication。本机测试中，新启动的模拟器上全量浏览、读取 50,000 点及其类型和权限用时约 3.5–7 s；模拟器基于 gopcua 服务端，长时间运行后自身会变慢。

另一个终端执行：

```powershell
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 endpoints
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 browse i=85
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 browse 'ns=2;i=85'
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 -json read 'ns=2;s=Counter' 'ns=2;s=Temperature'
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 -type Int32 -allow-write write 'ns=2;s=Counter' 123
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 -type String -allow-write write 'ns=2;s=Message' '供水正常'
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 -type Int32 -count 3 -allow-write write 'ns=2;s=Samples' '[4,5,6]'
.\bin\opcua-cli.exe -endpoint opc.tcp://127.0.0.1:4840 -record '.\通信历史' read 'ns=2;s=Counter'
```

所有参数放在操作名前。多个 NodeID 使用独立参数，不按逗号拆分。用户名由 `-username` 提供，密码读取 `OPCUA_PASSWORD` 环境变量。安全参数为 `-security-policy`、`-security-mode`、`-cert`、`-key`、`-server-cert`；`-help` 列出全部参数。

`endpoints` 的输出包含服务器返回的 `endpoint-host=admin-PC` 等参数，JSON 中对应 `endpoint_host` 字段。桌面程序可在“连接设置 › 发现端点”中查看并单独复制，连接后“服务器信息”中也会显示。该值取自服务器返回的端点 URL，可能与连接地址中的 IP 不同。

退出码：0 全部成功，1 通讯/单项/记录/读回失败，2 参数错误或写入未获允许。JSON 中整数使用十进制字符串保留完整的 64 位精度。

## 构建与验证

```powershell
go test -tags ci -count=1 ./...
go vet -tags ci ./...
powershell -NoProfile -ExecutionPolicy Bypass -File build/windows.ps1 -Version 1.1.7 -CompilerRoot D:\tools\winlibs-gcc16\mingw64
```

Windows GUI 构建需要 x64 MinGW；运行程序无需编译环境，需要支持 OpenGL 的图形驱动。最终主程序 `OPCUAAIStudio.exe` 上限为 30,000,000 字节，写入图标及版本资源后超限则构建失败。产物位于 `dist/windows-gui/`，ZIP 包含 GUI、CLI、模拟器、说明和版本文件；校验与构建清单保存在 ZIP 同级目录。`-tags ci` 使用 Fyne 软件驱动进行自动化测试。

演示节点：Counter、Temperature、Enabled、Message、Samples、ReadOnly，均在 ns=2；ReadOnly 只读。首版支持单工作区、Endpoint 发现、浏览分页、节点读写和轮询；历史读取、方法调用、原生订阅不在本版范围。本机演示是协议测试服务，尚未通过现场服务器或 PLC 实机认证。

OPC UA 库固定为 [gopcua/opcua v0.9.1](https://github.com/gopcua/opcua/tree/v0.9.1)。结构和开发说明见 [开发说明](docs/development.md)，首版验证结果见 [验证记录](docs/validation/verification.md)。

### v1.1.0 桌面工作区

连接输入与真实会话状态分离；主界面仅保留地址、端口、连接/断开。超时、证书、认证及保存连接配置移至连接菜单。顶部按单点/批量/全量切换，采集参数可折叠，数据区占满宽度，右侧质量统计可直接筛选；全局状态栏显示连接、轮询、记录异常和基准点位。保留六种主题以及菜单中的低频功能。


### v1.1.0 页面简化

主窗口仅保留「调试」工作页，常用单点/批量读取直接切换；全量读取使用小弹窗。节点浏览、通讯日志和 AI 诊断集中在「工具」菜单弹窗，减少主页面切换和标签数量。
