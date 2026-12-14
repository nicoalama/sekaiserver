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
3. Install and run sekai-server:

```bash
curl -sL https://sekailink.dev/install | sh -s -- \
  --relay=wss://core.sekailink.dev \
  --url-provider=https://sekailink.dev/t_YOUR_CODE \
  --api-key=sk_YOUR_API_KEY
```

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
      # main.go reads SEKAILINK_API_KEY (not API_KEY)
      - SEKAILINK_API_KEY=sk_YOUR_API_KEY
      - RELAY=ws://host.docker.internal:8080
      - URL_PROVIDER=https://sekailink.dev/t_YOUR_CODE
      - LOCAL_HOST=ollama
      - LOCAL_PORT=11434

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
| API key | `SEKAILINK_API_KEY` | `--api-key` | — |
| Local host | `LOCAL_HOST` | `--local-host` | `localhost` |
| Local port | `LOCAL_PORT` | `--local-port` | `11434` |
| Allow non-loopback backend | — | `--allow-external-host` | `false` |
| Max response body (MB) | — | `--max-body-size` | `10` |
| Config path | — | `--config` | platform default |
| Version (diagnostic, exits immediately) | — | `--version` | — |

## Protocol (agent ↔ core)

JSON messages over one persistent WebSocket (`sekai-core/internal/protocol`):

| Type | Direction | Payload |
|---|---|---|
| `auth` | agent → core | `{code, key}` (first message) |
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

Transitional note: today the agent authenticates with the credential
`code` + API key (the same key clients use). The target design
(enrollment token → server token for the agent, Gate keys for clients)
is tracked in the milestone issues #15/#26/#27.

## Related

- **sekai-core** — WebSocket relay / data plane ([repo](https://github.com/nicoalama/sekai-core))
- **sekailink** — Web dashboard / control plane ([repo](https://github.com/nicoalama/sekailink))
