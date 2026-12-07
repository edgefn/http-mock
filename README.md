<div align="center">

# http-mock

文件驱动的轻量 HTTP Mock Server。

[![CI](https://github.com/edgefn/http-mock/actions/workflows/ci.yml/badge.svg)](https://github.com/edgefn/http-mock/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/edgefn/http-mock)](https://github.com/edgefn/http-mock/releases)
[![Docker Image](https://img.shields.io/badge/ghcr.io-edgefn%2Fhttp--mock-blue)](https://github.com/edgefn/http-mock/pkgs/container/http-mock)
[![License](https://img.shields.io/github/license/edgefn/http-mock)](https://github.com/edgefn/http-mock/blob/main/LICENSE)

</div>

`http-mock` 用一个或多个 route YAML 文件把请求映射到本地响应文件，适合在本地开发、集成测试、代理联调和离线回放中稳定复现上游 HTTP 响应。

它不会引入复杂的脚本 DSL。对外只保留两层概念：

- route YAML：声明路径、方法、可选匹配规则和响应文件
- 数据根目录：存放 JSON、SSE、音频等响应文件，可按 endpoint 分目录组织

## 特性

- 文件驱动：响应内容来自数据根目录下的静态文件。
- 路由简单：支持精确路径和 `{param}` path segment 模板。
- 请求匹配：支持按请求 header 或 JSONPath 选择不同 mock 响应。
- 内容类型推断：内置 `.json`、`.sse`、`.mp3` 的常见 content type。
- 响应行为：支持固定延迟、随机延迟、自定义响应 header、内联响应体和 SSE 事件间隔。
- 配置校验：启动前检查 route YAML 和响应文件是否存在。
- 容器友好：提供 Dockerfile，可直接构建镜像运行。

## 安装

使用 Go 安装：

```bash
go install github.com/edgefn/http-mock/cmd/http-mock@latest
```

使用 Docker：

```bash
docker run --rm -p 18080:18080 \
  -v "$PWD/http-mock-data:/data:ro" \
  ghcr.io/edgefn/http-mock:latest
```

从源码运行：

```bash
git clone https://github.com/edgefn/http-mock.git
cd http-mock
go test ./...
go build ./cmd/http-mock
```

## 快速开始

准备数据目录：

```text
http-mock-data/
├── routes.yaml
└── v1/
    └── chat/
        └── completions/
            └── mock.json
```

编写 `routes.yaml`：

```yaml
routes:
  - path: /v1/chat/completions
    method: POST
    response_file: v1/chat/completions/mock.json
    content_type: application/json
```

启动服务：

```bash
http-mock serve --routes routes.yaml --data-root ./http-mock-data --listen :18080
```

发送请求：

```bash
curl -i http://127.0.0.1:18080/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{"messages":[{"role":"user","content":"hello"}]}'
```

## 命令

启动服务：

```bash
http-mock serve \
  --routes 'routes/*.yaml' \
  --data-root ./http-mock-data \
  --listen :18080
```

校验配置：

```bash
http-mock validate \
  --routes 'routes/*.yaml' \
  --data-root ./http-mock-data
```

常用 Make 命令：

```bash
make validate ROUTES='routes/*.yaml' DATA_ROOT=../http-mock-data
make run ROUTES='routes/*.yaml' DATA_ROOT=../http-mock-data LISTEN=:18080
make test
make build
```

`serve` 默认会为每个请求打印一行 Gin 风格的访问日志，包括响应状态码、完整处理耗时、客户端 IP、HTTP 方法和包含 query 的请求路径。例如：

```text
2026/07/21 14:32:10 [HTTP-MOCK] | 200 |        1.24ms |       127.0.0.1 | POST    "/v1/responses?stream=true"
```

访问日志不会记录请求体、响应体或 header。`validate` 只校验配置，不打印访问日志。

## 路由规则

每个 route YAML 顶层字段都是 `routes`，每个路由支持：

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `path` | 是 | 请求路径，必须以 `/` 开头 |
| `method` | 否 | HTTP 方法，默认 `GET`，会统一转为大写 |
| `response_file` | 否 | 响应文件路径；相对路径基于 `--data-root` 解析。未配置 `body_inline` 时必填 |
| `body_inline` | 否 | 直接在 route 内声明响应体，适合很短的错误响应；和 `response_file` 二选一 |
| `content_type` | 否 | 响应 `Content-Type`，为空时根据扩展名推断 |
| `status_code` | 否 | 响应状态码，默认 `200` |
| `headers` | 否 | 自定义响应 header |
| `delay` | 否 | 固定响应延迟，使用 Go duration 格式，例如 `500ms`、`60s` |
| `random_delay` | 否 | 额外随机响应延迟，包含 `min` 和 `max`，会叠加在 `delay` 后 |
| `stream_delay` | 否 | SSE 响应的事件间隔，使用 Go duration 格式，仅对 `text/event-stream` 生效 |
| `match` | 否 | 额外匹配条件，支持 header、query、form、jwt_form、JSONPath，或用 `all` 组合多个条件 |

`--routes` 可传单个文件或 Go filepath glob（例如 `routes/*.yaml`）。glob 命中的文件按字典序合并，文件内顺序保持不变；服务会在请求进入时检查匹配文件集合，文件新增、删除或变更后会懒加载新路由，加载失败时继续沿用上一份可用配置并记录日志。`response_file` 内容每次请求都会重新读取。

路径支持精确匹配：

```yaml
routes:
  - path: /v1/responses
    method: POST
    response_file: v1/responses/mock.json
```

也支持 `{param}` 模板。模板参数匹配同一 path segment 内的非空内容，适合 Gemini native endpoint 这类路径：

```yaml
routes:
  - path: /v1beta/models/{model}:generateContent
    method: POST
    response_file: v1beta/models/{model}:generateContent/text_mock.json
    content_type: application/json
```

`{?literal}` 可将一个固定路径段设为可选。例如下面的 route 同时匹配 `/v1/responses` 和 `/openai/v1/responses`；该语法只能作为完整 path segment 使用：

```yaml
routes:
  - path: /{?openai}/v1/responses
    method: POST
    response_file: v1/responses/mock.json
    content_type: application/json
```

同一 path segment 内还可以使用 `*` 通配符；`*` 不跨 `/`，可匹配空字符串：

```yaml
routes:
  - path: /v1beta*/models/{model}:streamGenerateContent
    method: POST
    response_file: v1beta/models/{model}:streamGenerateContent/text_real.sse
    content_type: text/event-stream
```

## 请求匹配

同一路径和方法下可以声明多条 route，`http-mock` 会按配置顺序寻找第一条匹配项。

按 JSONPath 匹配请求体：

```yaml
routes:
  - path: /v1/chat/completions
    method: POST
    match:
      json_path: stream
      equals: "true"
    response_file: v1/chat/completions/stream.sse
    content_type: text/event-stream

  - path: /v1/chat/completions
    method: POST
    response_file: v1/chat/completions/mock.json
    content_type: application/json
```

按 header 匹配：

```yaml
routes:
  - path: /v1/responses
    method: POST
    match:
      header: X-Mock-Case
      equals: error
    response_file: v1/responses/error.json
    status_code: 500
```

按 query 匹配，适合 Gemini native 流式接口这类 `?alt=sse` 请求。`path` 只写 URL path，不写 query：

```yaml
routes:
  - path: /v1beta/models/{model}:streamGenerateContent
    method: POST
    match:
      query: alt
      equals: sse
    response_file: v1beta/models/{model}:streamGenerateContent/text_real.sse
    content_type: text/event-stream
```

按 form 和 JWT assertion 形态匹配，适合 OAuth token endpoint：

```yaml
routes:
  - path: /oauth2/token
    method: POST
    match:
      all:
        - header: Content-Type
          equals: application/x-www-form-urlencoded
        - form: grant_type
          equals: urn:ietf:params:oauth:grant-type:jwt-bearer
        - jwt_form: assertion
    response_file: oauth2/token/mock.json
    content_type: application/json
```

`match.all` 内的每一项都必须命中。`jwt_form` 会从 `application/x-www-form-urlencoded`
body 中读取指定字段，并检查它是三段式 JWT，且 header 与 claims 段是合法 base64url JSON；它不校验签名。

## 响应内容

`response_file` 可以指向任意本地文件。常见扩展名会自动推断 content type：

| 扩展名 | Content-Type |
| --- | --- |
| `.json` | `application/json` |
| `.sse` | `text/event-stream` |
| `.mp3` | `audio/mpeg` |

其他扩展名默认使用 `application/octet-stream`。如果需要固定 content type，请在 route 中显式设置 `content_type`。

很短的响应也可以直接写在 route 中：

```yaml
routes:
  - path: /__case/inline-error/v1/responses
    method: POST
    status_code: 429
    body_inline: '{"error":{"message":"rate limited by http-mock"}}'
    content_type: application/json
```

## 响应行为

固定延迟适合模拟上游慢响应：

```yaml
routes:
  - path: /__case/slow/v1/chat/completions
    method: POST
    delay: 60s
    response_file: v1/chat/completions/mock.json
    content_type: application/json
```

随机延迟会叠加在 `delay` 之后，适合模拟网络抖动：

```yaml
routes:
  - path: /__case/jitter/v1/chat/completions
    method: POST
    delay: 200ms
    random_delay:
      min: 100ms
      max: 2s
    response_file: v1/chat/completions/mock.json
    content_type: application/json
```

自定义响应 header：

```yaml
routes:
  - path: /__case/header/v1/responses
    method: POST
    headers:
      X-Mock-Case: header
    response_file: v1/responses/mock.json
    content_type: application/json
```

SSE 响应可以按 event 块分段写出。`stream_delay` 会在相邻 SSE event 之间等待：

```yaml
routes:
  - path: /__case/slow-stream/v1/chat/completions
    method: POST
    response_file: v1/chat/completions/stream.sse
    content_type: text/event-stream
    stream_delay: 1s
```

### 内联延迟指令 `{{sleep <duration>}}`

SSE fixture 文件（`content_type: text/event-stream`）和行内 `body_inline` 支持在响应体内直接嵌入延迟指令：

```
event: response.created
data: {"type":"response.created"}

{{sleep 500ms}}
event: response.completed
data: {"type":"response.completed","usage":{"input_tokens":10,"output_tokens":5}}

data: [DONE]
```

写出第一个事件后等待 500 ms，再写出后续内容；`stream_delay` 和 `{{sleep}}` 可以同时使用，各自独立生效。

`{{sleep}}` 也可以嵌入同一事件的两条 `data:` 行之间，使 sleep 在写出第一行后、第二行前触发。要让两条 `data:` 行拼接后仍为合法 JSON，需在 JSON token 边界处分割——即在 `]` 或 `}` 等 token 之后、下一个 `,` 之前换行；SSE 规范插入的 `\n` 位于 token 之间属于合法 whitespace：

```
data: {"choices":[{"delta":{"content":"Hello"},"finish_reason":null}]
{{sleep 500ms}}data: ,"usage":null}

```

两条 `data:` 行的拼接结果为 `{"choices":[...]` + `\n` + `,"usage":null}`，`\n` 位于 `]` 和 `,` 之间，是合法的 JSON whitespace，整体为合法 JSON 对象。

若 `{{sleep}}` 前有空行（`\n\n` 事件边界），前一个事件已先行分发，sleep 触发时开始的是新事件，两条 `data:` 行不会拼接。

**注意**：`{{sleep}}` 会匹配响应体任意位置，包括 SSE 注释行（以 `:` 开头的行）。在注释中写 `{{sleep 90s}}` 会触发 90 s 等待。避免在注释文本中出现 `{{sleep ` 字节序列。

**保留语法**：`{{sleep <duration>}}` 是保留的 fixture 指令。任何合法非负 duration 的匹配都会被消费并执行等待，**无论出现在响应体的哪个位置，包括 JSON 字符串值内部**。例如：

```
data: {"delta":"Hello{{sleep 100ms}} world"}
```

输出的不是完整的 `data: {"delta":"Hello{{sleep 100ms}} world"}` ——`{{sleep 100ms}}` 会被提取并执行等待，实际写出的是 `data: {"delta":"Hello` 后暂停 100 ms 再写出 ` world"}`。

如果 fixture 文件需要在响应体中原样输出 `{{sleep ...}}` 文本，可以在 JSON 字符串中对花括号使用 JSON Unicode 转义（`\u007b` 代表 `{`，`\u007d` 代表 `}`）。例如，fixture 文件应写为：

```
data: {"delta":"\u007b\u007bsleep 100ms\u007d\u007d world"}
```

fixture 文件中不出现原始的 `{{sleep ` 字节序列，服务端不会触发该指令；客户端解析 JSON 后得到的字符串仍是正常的 `{{sleep 100ms}} world`。指令仅对 `text/event-stream` 响应生效；`application/json` 等其他响应不处理此指令。

## 错误码

- `404 mock route not found`：没有任何路径匹配。
- `404 mock route not matched`：路径和方法匹配，但 `match` 条件未命中。
- `405 method not allowed`：路径存在，但 HTTP 方法不匹配。
- `500`：响应文件读取失败或服务内部错误。

## GitHub Actions

- push 到 `main` 或向 `main` 提交 PR：运行测试和 Go 编译检查，不构建或推送容器镜像。
- 容器镜像只在版本 tag 发布流程中构建，保留 `linux/amd64` 和 `linux/arm64` 双架构；不再更新 `edge` 和 `sha-*` 标签，已有标签保留历史内容。
- push `v*` tag：发布 GitHub Release 二进制产物，并发布 `latest`、semver 和 tag 镜像。

## License

[MIT](./LICENSE)
