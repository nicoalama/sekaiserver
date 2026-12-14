#!/bin/sh
set -eu

REPO="nicoalama/sekaiserver"
VERSION="${SEKAISER_VERSION:-latest}"
INSTALL_DIR="${SEKAISER_INSTALL_DIR:-/usr/local/bin}"
CONFIG_DIR="${HOME}/.sekai-server"
CONFIG_FILE="${CONFIG_DIR}/config.json"
BIN_NAME="sekai-server"

# ── Parse flags ──────────────────────────────────────────────────────────────
URL_PROVIDER=""
API_KEY=""
ENROLL=""
LOCAL_PORT=""
LOCAL_HOST=""
RELAY=""

while [ $# -gt 0 ]; do
  case "$1" in
    --uninstall)      exec "$(dirname "$0")/uninstall.sh" --yes ;;
    --url-provider=*) URL_PROVIDER="${1#*=}" ;;
    --api-key=*)      API_KEY="${1#*=}" ;;
    --enroll=*)       ENROLL="${1#*=}" ;;
    --local-port=*)   LOCAL_PORT="${1#*=}" ;;
    --local-host=*)   LOCAL_HOST="${1#*=}" ;;
    --relay=*)        RELAY="${1#*=}" ;;
    --install-dir=*)  INSTALL_DIR="${1#*=}" ;;
    *)
      echo "Unknown option: $1"
      echo "Usage: install.sh [--uninstall] [--enroll=TOKEN] [--url-provider=URL] [--api-key=KEY] [--local-port=PORT] [--local-host=HOST] [--relay=URL]"
      exit 1
      ;;
  esac
  shift
done

# ── Resolve config values (flag > env > default) ─────────────────────────────
# Nunca se lee de stdin a secas: con `curl | sh` stdin ES el script y
# `read` consumiría el instalador (issue #16). Si falta info y hay TTY,
# se pregunta por /dev/tty; si no, se falla con instrucciones claras.
INTERACTIVE=false
TTY_DEV=""
if [ -c /dev/tty ] && [ -r /dev/tty ] && [ -w /dev/tty ]; then
  TTY_DEV="/dev/tty"
fi

[ -z "$RELAY" ] && RELAY="${SEKAILINK_RELAY:-wss://core.sekailink.dev}"
[ -z "$URL_PROVIDER" ] && URL_PROVIDER="${SEKAILINK_URL_PROVIDER:-https://sekailink.dev}"
[ -z "$API_KEY" ] && API_KEY="${SEKAILINK_API_KEY:-}"
[ -z "$ENROLL" ] && ENROLL="${SEKAILINK_ENROLL:-}"

if [ -z "$ENROLL" ] && [ -z "$API_KEY" ]; then
  if [ -n "$TTY_DEV" ]; then
    INTERACTIVE=true
    echo "=============================================="
    echo "  sekai-server installer"
    echo "=============================================="
    echo ""
    printf "Your credential URL from the dashboard: " > "$TTY_DEV"
    read -r URL_PROVIDER < "$TTY_DEV"
    printf "Your API key: " > "$TTY_DEV"
    read -r API_KEY < "$TTY_DEV"
    echo ""
  else
    echo "Error: falta la credencial de instalación." >&2
    echo "Pasá --enroll=<token> (recomendado, desde el dashboard) o --api-key=<key> (legacy):" >&2
    echo "  curl -sL https://sekailink.dev/install | sh -s -- --enroll=<token> --relay=wss://core.sekailink.dev --url-provider=https://sekailink.dev" >&2
    exit 1
  fi
fi

# ── Detect OS and architecture ───────────────────────────────────────────────
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$OS" in
  linux)   OS="linux" ;;
  darwin)  OS="darwin" ;;
  mingw*|msys*|cygwin*) OS="windows" ;;
  *)
    echo "Unsupported OS: $OS"
    exit 1
    ;;
esac

case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "Unsupported architecture: $ARCH"
    exit 1
    ;;
esac

# Windows arm64 not supported
if [ "$OS" = "windows" ] && [ "$ARCH" = "arm64" ]; then
  echo "Windows arm64 is not supported yet."
  exit 1
fi

# ── Resolve download URL ─────────────────────────────────────────────────────
EXT=""
[ "$OS" = "windows" ] && EXT=".exe"

if [ "$VERSION" = "latest" ]; then
  DOWNLOAD_URL="https://github.com/${REPO}/releases/latest/download/${BIN_NAME}-${OS}-${ARCH}${EXT}"
else
  DOWNLOAD_URL="https://github.com/${REPO}/releases/download/${VERSION}/${BIN_NAME}-${OS}-${ARCH}${EXT}"
fi

# ── Download binary ───────────────────────────────────────────────────────────
echo "Downloading sekai-server ${VERSION} for ${OS}/${ARCH}..."

TEMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TEMP_DIR"' EXIT

DOWNLOAD_FILE="${TEMP_DIR}/${BIN_NAME}${EXT}"
CHECKSUM_FILE="${TEMP_DIR}/checksums.txt"

if [ "$VERSION" = "latest" ]; then
  CHECKSUM_URL="https://github.com/${REPO}/releases/latest/download/checksums.txt"
else
  CHECKSUM_URL="https://github.com/${REPO}/releases/download/${VERSION}/checksums.txt"
fi

if command -v curl >/dev/null 2>&1; then
  curl -fsSL "$DOWNLOAD_URL" -o "$DOWNLOAD_FILE"
  curl -fsSL "$CHECKSUM_URL" -o "$CHECKSUM_FILE"
elif command -v wget >/dev/null 2>&1; then
  wget -q "$DOWNLOAD_URL" -O "$DOWNLOAD_FILE"
  wget -q "$CHECKSUM_URL" -O "$CHECKSUM_FILE"
else
  echo "Error: need curl or wget to download"
  exit 1
fi

# ── Verify SHA256 ─────────────────────────────────────────────────────────────
BINARY_FILENAME="${BIN_NAME}-${OS}-${ARCH}${EXT}"
EXPECTED_HASH="$(grep "${BINARY_FILENAME}" "$CHECKSUM_FILE" | awk '{print $1}')"

if [ -z "$EXPECTED_HASH" ]; then
  echo "Error: no se encontró checksum para ${BINARY_FILENAME}"
  rm -f "$DOWNLOAD_FILE" "$CHECKSUM_FILE"
  exit 1
elif command -v sha256sum >/dev/null 2>&1; then
  COMPUTED_HASH="$(sha256sum "$DOWNLOAD_FILE" | awk '{print $1}')"
  if [ "$EXPECTED_HASH" != "$COMPUTED_HASH" ]; then
    echo "Error: checksum no coincide!"
    echo "  Esperado: ${EXPECTED_HASH}"
    echo "  Obtenido: ${COMPUTED_HASH}"
    rm -f "$DOWNLOAD_FILE" "$CHECKSUM_FILE"
    exit 1
  fi
  echo "Checksum SHA256 verificado correctamente."
elif command -v shasum >/dev/null 2>&1; then
  COMPUTED_HASH="$(shasum -a 256 "$DOWNLOAD_FILE" | awk '{print $1}')"
  if [ "$EXPECTED_HASH" != "$COMPUTED_HASH" ]; then
    echo "Error: checksum no coincide!"
    echo "  Esperado: ${EXPECTED_HASH}"
    echo "  Obtenido: ${COMPUTED_HASH}"
    rm -f "$DOWNLOAD_FILE" "$CHECKSUM_FILE"
    exit 1
  fi
  echo "Checksum SHA256 verificado correctamente."
else
  echo "Error: no se pudo verificar checksum (falta sha256sum o shasum)"
  rm -f "$DOWNLOAD_FILE" "$CHECKSUM_FILE"
  exit 1
fi

rm -f "$CHECKSUM_FILE"
chmod +x "$DOWNLOAD_FILE"

# ── Move to install directory ────────────────────────────────────────────────
if [ "$OS" = "windows" ]; then
  mv "$DOWNLOAD_FILE" "./${BIN_NAME}${EXT}"
  INSTALLED_PATH="$(pwd)/${BIN_NAME}${EXT}"
else
  if [ -d "$INSTALL_DIR" ] && [ -w "$INSTALL_DIR" ]; then
    mv "$DOWNLOAD_FILE" "${INSTALL_DIR}/${BIN_NAME}"
    INSTALLED_PATH="${INSTALL_DIR}/${BIN_NAME}"
  else
    mkdir -p "${HOME}/.local/bin"
    mv "$DOWNLOAD_FILE" "${HOME}/.local/bin/${BIN_NAME}"
    INSTALLED_PATH="${HOME}/.local/bin/${BIN_NAME}"
    echo "Warning: could not write to ${INSTALL_DIR}, installed to ${INSTALLED_PATH}"
    echo "Add ${HOME}/.local/bin to your PATH if not already."
  fi
fi

echo "Installed to ${INSTALLED_PATH}"

# ── Save config ──────────────────────────────────────────────────────────────
# Set defaults for non-required fields
LOCAL_HOST="${LOCAL_HOST:-localhost}"
LOCAL_PORT="${LOCAL_PORT:-11434}"

mkdir -p "$CONFIG_DIR"
chmod 700 "$CONFIG_DIR" 2>/dev/null || true

if [ -n "$ENROLL" ]; then
  # El binario canjea el enrollment token (un solo uso) y guarda el
  # server token durable en la config con permisos 0600. Si el token
  # ya fue usado o expiró, esto falla acá, a la vista, y el script
  # aborta (set -e) antes de levantar el daemon. El enrollment
  # token en sí nunca se escribe a disco.
  echo "Enrolling with ${URL_PROVIDER}..."
  "${INSTALLED_PATH}" --enroll="${ENROLL}" --enroll-only \
    --relay="${RELAY}" \
    --url-provider="${URL_PROVIDER}" \
    --local-host="${LOCAL_HOST}" \
    --local-port="${LOCAL_PORT}"
else
  # Camino legacy (--api-key): config creada sólo por el owner.
  ( umask 077; cat > "$CONFIG_FILE" << EOF
{
  "relay": "${RELAY}",
  "url_provider": "${URL_PROVIDER}",
  "api_key": "${API_KEY}",
  "local_host": "${LOCAL_HOST}",
  "local_port": ${LOCAL_PORT}
}
EOF
  )
  chmod 600 "$CONFIG_FILE" 2>/dev/null || true
fi

echo "Config saved to ${CONFIG_FILE}"

# ── Start sekai-server ──────────────────────────────────────────────────────
START_NOW=true
if [ "$INTERACTIVE" = true ] && [ -n "$TTY_DEV" ]; then
  echo ""
  printf "Start sekai-server now? [Y/n] " > "$TTY_DEV"
  read -r START_REPLY < "$TTY_DEV"
  case "$START_REPLY" in
    n|N|no|NO) START_NOW=false ;;
  esac
fi

if [ "$START_NOW" = true ]; then
  echo ""
  echo "Starting sekai-server..."
  echo ""

  # Logs a archivo (no a /dev/null): si la conexión falla, el usuario
  # ve el motivo sin re-correr el binario a mano.
  LOG_FILE="${CONFIG_DIR}/sekai-server.log"
  if [ "$OS" = "windows" ]; then
    "${INSTALLED_PATH}" > "${LOG_FILE}" 2>&1 &
  else
    nohup "${INSTALLED_PATH}" > "${LOG_FILE}" 2>&1 &
  fi

  PID=$!
  echo "sekai-server started (PID: ${PID})"
  echo ""
  echo "Logs: tail -f ${LOG_FILE}"
  echo "To stop, run: kill ${PID}"
fi
