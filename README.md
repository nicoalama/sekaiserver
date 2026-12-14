# sekai-server

**Sekai Link tunnel agent** — a lightweight Go binary that runs on your machine and connects your local LLM (Ollama, LM Studio, etc.) to the cloud via a persistent outbound WebSocket to `sekai-core`.

> Canonical architecture (transport, privacy, plans, deploy):
> [`sekailink/docs/architecture.md`](https://github.com/nicoalama/sekailink/blob/main/docs/architecture.md)

## How it works

```
OpenAI-compatible client
        │  HTTPS  https://<host>/t_<code>/v1/chat/completions  + API key
        ▼
   sekai-core (data plane)
        │  WebSocket (wss://<core>/ws) — agent connects OUTBOUND
        ▼
   sekai-server  ← you are here
        │  HTTP localhost
        ▼
   Ollama / LM Studio / any OpenAI-compatible local backend
```

- The web (`sekailink.dev`) is the **control plane**: login,
  dashboard and credential management. Legacy `/t_<code>/...` URLs are
  forwarded by the web to the core while `SEKAI_CORE_URL` is configured.
- The agent never polls anything and never accepts inbound connections.
- Streaming is passthrough: chunks (including SSE `[DONE]`) are forwarded
  as-is. Prompt/response content is not stored anywhere in the stack.
  If the downstream client stops consuming, the core aborts the stream
  and cancels upstream (#13); the agent then stops reading from the
  local backend immediately.

## Quick start

1. Go to **[sekailink.dev](https://sekailink.dev)** and log in.
2. Create a credential. You get a **URL Provider** (`/t_<code>`) and an
   **API Key** — the key is shown **once**; copy it then. Rotate it any
   time from the credential dashboard.
3. Generate an **install token** from the credential dashboard
   ("Generate install token", single-use, 15 minutes) and install:

```bash
curl -sL https://sekailink.dev/install | sh -s -- \
  --enroll=enr_YOUR_ENROLLMENT_TOKEN \
  --relay=wss://core.sekailink.dev \
  --url-provider=https://sekailink.dev
```

On first start the agent exchanges the token at `POST /api/enroll`
for its own durable **server token**, saved to the config file
(`0600`). The install command contains no long-lived credential,
and the agent never receives your client API key. Reusing an
enrollment token fails with a clear error (`already used` /
`expired`). `--api-key=sk_...` still works as a legacy fallback.

> `core.sekailink.dev` is the planned production core host (deployment
> pending). Until it is live, point `--relay` at a self-hosted core, e.g.
> `--relay=ws://localhost:8080`.

### Docker

```yaml
services:
  ollama:
    image: ollama/ollama:latest
    restart: unless-stopped
    volumes:
      - ollama_data:/root/.ollama
    ports:
      - "11434:11434"

  sekai-server:
    image: ghcr.io/nicoalama/sekai-server:latest
    restart: unless-stopped
    depends_on:
      - ollama
    environment:
      # Server token from enrollment (or SEKAILINK_ENROLL=<token> for
      # first start). main.go reads SEKAILINK_API_KEY only as legacy.
      - SEKAILINK_SERVER_TOKEN=srv_YOUR_SERVER_TOKEN
      - RELAY=ws://host.docker.internal:8080
      - URL_PROVIDER=https://sekailink.dev/t_YOUR_CODE
      - LOCAL_HOST=ollama
      - LOCAL_PORT=11434
      - ALLOW_EXTERNAL_HOST=true

volumes:
  ollama_data:
```

```bash
docker compose up -d
```

4. Point any OpenAI-compatible client at
   `https://sekailink.dev/t_YOUR_CODE/v1/chat/completions` with
   your API key (`x-api-key` header or `Authorization: Bearer`).

## Configuration

Priority: environment variable > CLI flag > config file.

| Setting | Env var | Flag | Default |
|---|---|---|---|
| Core WebSocket | `RELAY` | `--relay` | `ws://localhost:8080` |
| Credential URL | `URL_PROVIDER` | `--url-provider` | — |
| API key (legacy) | `SEKAILINK_API_KEY` | `--api-key` | — |
| Server token | `SEKAILINK_SERVER_TOKEN` | `--server-token` | — (config file after enrollment) |
| Enrollment token (one-time) | `SEKAILINK_ENROLL` | `--enroll` | — (`--enroll-only` exchanges and exits) |
| Local host | `LOCAL_HOST` | `--local-host` | `localhost` |
| Local port | `LOCAL_PORT` | `--local-port` | `11434` |
| Allow non-loopback backend | `ALLOW_EXTERNAL_HOST` | `--allow-external-host` | `false` |
| Max response body (MB) | — | `--max-body-size` | `10` |
| Config path | — | `--config` | platform default |
| Version (diagnostic, exits immediately) | — | `--version` | — |

## Protocol (agent ↔ core)

JSON messages over one persistent WebSocket (`sekai-core/internal/protocol`):

| Type | Direction | Payload |
|---|---|---|
| `auth` | agent → core | `{code, key, serverId?}` (first message; `key` is the server token when enrolled) |
| `auth_ok` / `error` | core → agent | — |
| `request` | core → agent | `{id, method, path, headers, body?, stream}` |
| `response` | agent → core | `{id, statusCode, headers, body}` |
| `stream_chunk` / `stream_end` | agent → core | `{id, data}` / `{id}` |
| `cancel` | core → agent | `{id}` — abort the in-flight local request |
| `heartbeat` | agent → core | keepalive |

Liveness uses WebSocket ping/pong frames (30 s ping, 75 s read
deadline) in both directions, independent of the `heartbeat` message:
idle connections stay up behind proxies and dead ones are detected
so the agent reconnects (#11).

Enrollment (issue #15): enrolled agents authenticate with
`code` + their durable server token; the client API key stays with
the client and is never sent to the agent. Legacy `--api-key`
agents still authenticate during the transition; Gate keys for
clients are tracked in #26/#27.

## Related

- **sekai-core** — WebSocket relay / data plane ([repo](https://github.com/nicoalama/sekai-core))
- **sekailink** — Web dashboard / control plane ([repo](https://github.com/nicoalama/sekailink))
