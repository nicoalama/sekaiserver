# sekai-server — Especificación vigente

> **Estado (dic 2026):** reemplaza a la spec original, que describía un
> WebSocket en Vercel (`/api/gateway/connect`, challenge-response HMAC,
> mapa en Edge Functions) que **nunca existió en producción**.
> La fuente de verdad de arquitectura es
> [`sekailink/docs/architecture.md`](https://github.com/nicoalama/sekailink/blob/main/docs/architecture.md).
> Este archivo describe sólo el agente y su protocolo con el core.

## Qué es

Binario Go standalone en la máquina del usuario. Abre una conexión
WebSocket **saliente** contra `sekai-core`, autentica, y reenvía cada
request entrante a su backend LLM local (`http://{local_host}:{local_port}`),
devolviendo la respuesta —o los chunks SSE— por el mismo socket.
Sin puertos entrantes, sin IP pública, sin polling.

## Flujo

1. El usuario crea una credencial en la web: obtiene `code` (`t_...`),
   `urlProvider` y una **API key random** que se muestra una sola vez.
2. Genera un **install token** (enrollment, un solo uso, 15 min)
   desde el dashboard e instala el agente con `--enroll=<token>`,
   `--relay` y `--url-provider` (origen web). `--api-key` sigue
   como legacy temporal.
3. Al primer arranque el agente canjea el token en
   `POST /api/enroll` por su **server token durable** (+ `server_id`,
   `code`, `url_provider`), lo guarda en la config (`0600`) y nunca
   ve la API key de cliente. Reusar el token falla (`already used`).
4. El agente deriva el `code` desde `urlProvider`, conecta a
   `wss://{relay}/ws` y manda `auth {code, key, serverId}` (key =
   server token) como primer mensaje.
5. Por cada `request` recibido, proxa al backend local:
   - respuesta completa → un mensaje `response`;
   - streaming → mensajes `stream_chunk` hasta `stream_end`, con el
     payload SSE tal cual (incluido `[DONE]`).
6. Ante caídas, reconecta (backoff simple; backoff exponencial + jitter
   es el issue #44).

## Protocolo de wire

Definido en `sekai-core/internal/protocol/messages.go` y espejado en
`sekaiserver/internal/protocol/messages.go`:

| Mensaje | Payload |
|---|---|
| `auth` (agent→core, primero) | `{"code": "...", "key": "...", "serverId": "..."}` |
| `auth_ok` / `error` | — / `{"message": "..."}` |
| `request` (core→agent) | `{"id", "method", "path", "headers", "body"?, "stream"}` |
| `response` (agent→core) | `{"id", "statusCode", "headers", "body"}` |
| `stream_chunk` (agent→core) | `{"id", "data"}` — fragmento SSE crudo |
| `stream_end` (agent→core) | `{"id"}` |
| `cancel` (core→agent) | `{"id"}` — abortar el request local en curso |
| `heartbeat` (agent→core) | keepalive (gorilla/websocket ping/pong nativo) |

Reglas:

- El primer mensaje **debe** ser `auth`; si no, el core cierra.
- Una conexión por `code`: si llega otra, la anterior se cierra.
- El core no normaliza ni persiste contenido; el agente tampoco
  bufferiza respuestas completas en modo streaming.

## Autenticación (transicional → destino)

Hoy: el agente enrolado usa `{code, server token, serverId}`; el core
valida el hash scrypt desde el snapshot firmado y el proxy HTTP sigue
validando la API key de cliente por separado. El fallback legacy
(`{code, API key}`) existe sólo para instalaciones viejas y el core lo
loggea.

Destino (Fase 1): Gate keys separadas para clientes (issues #26, #27).
El agente no debe ver Gate keys.

## Configuración

Fuentes (prioridad): env var > flag > archivo.

| Env var | Flag | Default |
|---|---|---|
| `RELAY` | `--relay` | `ws://localhost:8080` |
| `URL_PROVIDER` | `--url-provider` | — |
| `SEKAILINK_API_KEY` (legacy) | `--api-key` | — |
| `SEKAILINK_SERVER_TOKEN` | `--server-token` | config tras enrollment |
| `SEKAILINK_ENROLL` | `--enroll` | — (un solo uso; `--enroll-only` sale tras canjear) |
| `LOCAL_HOST` | `--local-host` | `localhost` |
| `LOCAL_PORT` | `--local-port` | `11434` |
| — | `--allow-external-host` | `false` (sólo loopback) |
| — | `--max-body-size` | `10` (MB) |
| — | `--config` | default por plataforma |

La validación de host/TLS/SSRF del backend local es el issue #45;
el modo daemon no interactivo, el #28.

## Instalación

```bash
curl -sL https://sekailink.dev/install | sh -s -- \
  --enroll=enr_YOUR_TOKEN \
  --relay=wss://core.sekailink.dev \
  --url-provider=https://sekailink.dev
```

`install.sh` descarga el binario del release correcto (OS/arch),
verifica SHA256 contra `checksums.txt`, canjea el enrollment
(`--enroll-only`, que persiste la config `0600`) o guarda la config
legacy, y arranca el daemon con logs en
`~/.sekai-server/sekai-server.log`. No lee de stdin (en `curl | sh`
stdin es el script); sin TTY y sin flags, falla con instrucciones
(issue #16).

## Fuera de alcance (explícito)

- Nada de WebSocket en Vercel: la web es control plane; el único
  WebSocket es agente↔core.
- Nada de polling: ni el agente pollea la web, ni la web guarda
  prompts/responses (eliminado en el issue #4).
- Nada de keys derivadas por HMAC desde el `code` (eliminado en #6).
