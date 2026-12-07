#!/bin/sh
set -eu

MODE="${TRANS_TLS_MODE:-self_signed}"
HTTPS_PORT_EXT="${HTTPS_PORT:-8443}"

case "$MODE" in
  http)
    cat > /tmp/Caddyfile <<'EOF'
{
  auto_https off
}

:80 {
  reverse_proxy trans-app:8080 {
    flush_interval -1
  }
}
EOF
    ;;
  custom)
    cat > /tmp/Caddyfile <<EOF
{
  auto_https disable_redirects
}

:80 {
  redir https://{host}:${HTTPS_PORT_EXT}{uri} permanent
}

:443 {
  tls /certs/cert.pem /certs/key.pem
  reverse_proxy trans-app:8080 {
    flush_interval -1
  }
}
EOF
    ;;
  self_signed|*)
    cat > /tmp/Caddyfile <<EOF
{
  auto_https disable_redirects
  on_demand_tls {
    ask http://trans-app:8080/api/system/health
  }
}

:80 {
  redir https://{host}:${HTTPS_PORT_EXT}{uri} permanent
}

:443 {
  tls internal {
    on_demand
  }
  reverse_proxy trans-app:8080 {
    flush_interval -1
  }
}
EOF
    ;;
esac

exec caddy run --config /tmp/Caddyfile --adapter caddyfile
