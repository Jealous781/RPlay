#!/usr/bin/env bash
set -euo pipefail

LISTEN_TARGET="${1:-http://127.0.0.1:8080}"

if ! command -v tailscale >/dev/null 2>&1; then
	echo "error: tailscale CLI not found in PATH" >&2
	exit 1
fi

if ! tailscale status >/dev/null 2>&1; then
	echo "error: tailscaled is not running or node is not authenticated (run 'tailscale up')" >&2
	exit 1
fi

echo "Configuring Tailscale Serve -> ${LISTEN_TARGET}"
tailscale serve --bg "${LISTEN_TARGET}"

STATUS_OUTPUT="$(tailscale serve status)"
TS_URL="$(printf '%s\n' "${STATUS_OUTPUT}" | grep -oE 'https://[A-Za-z0-9._-]+\.ts\.net(:[0-9]+)?' | head -n 1 || true)"

if [ -n "${TS_URL}" ]; then
	echo "RPlay is available on your tailnet at: ${TS_URL}"
else
	echo "Tailscale Serve configured (check DNS MagicDNS/HTTPS settings if no *.ts.net URL is shown)."
fi

echo ""
echo "Current tailscale serve status:"
printf '%s\n' "${STATUS_OUTPUT}"
