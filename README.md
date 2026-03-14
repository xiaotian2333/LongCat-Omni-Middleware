# LongCat-Omni-Middleware

一个用于 LongCat-Flash-Omni-2603 模型的轻量级反向代理与请求/流式响应修正中间件。它在转发请求时规范化消息格式，并在流式响应中把`累计文本`修正为`增量 delta`，以兼容 OpenAI 风格的 SSE。

## 功能
- 反向代理到上游 `UPSTREAM_BASE`
- 对 Omni 模型请求进行 JSON 改写
  - 规范化 `messages` 中的 `system/user/assistant` 内容结构
  - 自动补充 `output_modalities`
  - `stream=true` 时自动补充 `stream_options.include_usage=true`
- 修正 `text/event-stream` 的响应
  - 将累计内容转换为增量 `delta`
  - 兼容 `[DONE]` 结束标记

## 运行要求
- Go 1.22

## 快速开始
```bash
go run .
```

默认监听 `:8080`，并将请求转发到 `https://api.longcat.chat/openai`。

## 环境变量
- `UPSTREAM_BASE`：上游接口基础地址  
  默认 `https://api.longcat.chat/openai`
- `LISTEN_ADDR`：监听地址  
  默认 `:8080`
- `OUTPUT_MODALITIES`：输出模态列表（逗号分隔）  
  默认 `text`  
  示例：`text,image`

## 接口行为
- `GET /v1/models`  
  直接返回固定模型列表（`LongCat-Flash-Omni-2603`），不透传上游。
- 其他路径  
  透传到上游，并按需改写请求/响应。

## 请求改写说明
当请求中的 `model` 包含 `omni`（大小写不敏感）时：
- `messages` 会被转换为统一的 `[{type:"text", text:"..."}]` 结构
- `assistant` 消息会被强制改写成 `system`（避免上游不接受）
- `output_modalities` 不存在时自动注入
- `stream=true` 时自动补充 `stream_options.include_usage=true`

## 构建
```bash
go build -o longcat-omni-middleware
```

## 运行示例
```bash
UPSTREAM_BASE=https://api.longcat.chat/openai \
LISTEN_ADDR=:8080 \
OUTPUT_MODALITIES=text \
./longcat-omni-middleware
```
