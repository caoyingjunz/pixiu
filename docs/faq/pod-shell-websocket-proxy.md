# FAQ-010 连接 Pod Shell 时 WebSocket 握手被网关或代理拒绝

- **分类**：容器服务 / Pod Shell
- **涉及组件**：Pod Shell / Pixiu 后端 / Nginx 或其他反向代理 / WebSocket

## 现象

用户打开 Pod Shell 时，页面提示：

> 连接失败：后端预检通过，WebSocket 握手被网关/代理拒绝（请检查 WS 代理是否开启、令牌是否有效）

后端预检请求可以正常返回，但终端无法建立连接，无法进入 Pod Shell。

## 根因

Pod Shell 在预检通过后，还需要通过 WebSocket 建立持续的交互连接。当前端访问 Pixiu 后端前配置了 Nginx 或其他反向代理时，如果代理没有正确转发 WebSocket 的升级请求，握手会被网关或代理拒绝。

常见原因包括：

- 未使用 HTTP/1.1 转发到后端；
- 未转发 `Upgrade` 请求头；
- `Connection` 请求头未设置为 `upgrade`；
- 代理缓冲或超时配置不适合长连接。

## 验证方式

1. 确认直接访问 Pixiu 后端时 Pod Shell 是否正常。若直连正常、经过代理失败，通常可以确定是代理配置问题。
2. 查看浏览器开发者工具的 **Network** → WebSocket 请求：
   - 状态不是 `101 Switching Protocols`，说明 WebSocket 升级未成功；
   - 请求经过代理后，`Upgrade` 或 `Connection` 头缺失，说明代理未正确转发升级请求。
3. 查看 Nginx 错误日志，重点关注 WebSocket 握手失败、上游连接关闭或超时等信息。

## 解决方案

### Nginx 配置

在 Nginx 配置的 `http` 级别增加 `map`。`map` 不能放在 `server` 或 `location` 内：

```nginx
http {
    map $http_upgrade $connection_upgrade {
        default upgrade;
        ''      close;
    }

    # 其他 http 配置...
}
```

在代理 Pixiu 后端的现有 `server/location` 中增加或确认以下配置。请保留当前环境已有的 `proxy_pass` 配置，并根据实际部署地址填写，不要直接照抄示例地址：

```nginx
location / {
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;

    # 保留现有的 proxy_pass 配置，并按实际地址填写
    # proxy_pass http://<pixiu-backend-address>:<port>;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;

    proxy_buffering off;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
}
```

检查并重新加载 Nginx：

```bash
nginx -t
nginx -s reload
```

重新加载后刷新 Pixiu 页面，再次打开 Pod Shell。若代理链路中还有 CDN、Ingress、API 网关或其他反向代理，也需要在对应链路上开启 WebSocket 转发。

## 备注 / 风险

- `proxy_set_header Connection $connection_upgrade;` 依赖 `http` 级别的 `map` 配置；仅在 `location` 中写这一行但未定义 `map`，Nginx 配置会检查失败或无法正确完成升级。
- 不建议将 `Connection` 固定为 `close`；这会阻止 WebSocket 升级。使用 `map` 可以兼容普通 HTTP 请求和 WebSocket 请求。
- 如果 WebSocket 已返回 `101` 但随后断开，再检查代理超时、网络连接稳定性、后端服务日志以及登录令牌有效性。
- 变更 Nginx 配置前请保留备份，并确认配置文件中没有重复或冲突的 `location` 规则。
