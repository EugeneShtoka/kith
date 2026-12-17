#!/usr/bin/env bash
#
# deps-check.sh — what each client links, transitively. depguard sees one file's
# direct imports; this sees the whole graph, so a package two hops away cannot carry
# the cache, the Matrix SDK or a model server into a binary that must not have them.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

mod=github.com/EugeneShtoka/kith
# The single-writer cache, the mesh store and its data model, the crypto store's driver
# and the Matrix SDK.
daemon_only="^($mod/internal/(db|matrix|session|modelsetup|mesh)|maunium\.net/go/mautrix|modernc\.org/sqlite)(/|$)"
# The model clients and the process that serves a model.
models="^$mod/internal/(llamacpp|llm)$"
# What draws a terminal UI: Charm's libraries, and the packages built on them.
drawing="^(charm\.land/|github\.com/charmbracelet/|$mod/internal/(tui|theme)$)"

status=0
check() {
	local pkg=$1 pattern=$2 why=$3 tags=${4:-goolm} found
	# cgo on: kith-gio's window files (the gio tag) are cgo; listing needs no C compiler.
	found="$(CGO_ENABLED=1 GOFLAGS=-tags=$tags go list -deps "$pkg" | grep -E "$pattern" || true)"
	if [[ -n $found ]]; then
		echo "deps-check: $pkg links what it must not ($why):" >&2
		sed 's/^/  /' <<<"$found" >&2
		status=1
	fi
}

check ./cmd/kith-mcp "$daemon_only" "it talks to the daemon, never to the cache or the homeserver"
check ./internal/tui "$daemon_only" "the TUI reaches everything through api.Backend"
check ./internal/daemon "$daemon_only" "clients link the wire"
check ./internal/tui "$models" "model work runs in the daemon"
check ./cmd/kith-mcp "$models" "model work runs in the daemon"
check ./cmd/kithd "$drawing" "the daemon is headless: it draws nothing"
check ./cmd/kith-mcp "$drawing" "kith-mcp is headless: it draws nothing"
check ./cmd/kith-notify "$daemon_only" "it shows what the daemon publishes, never reading the cache"
check ./cmd/kith-notify "$models" "model work runs in the daemon"
check ./cmd/kith-notify "$drawing" "kith-notify is headless: it draws nothing"
check ./cmd/kith-relay "$daemon_only" "it forwards to the daemon, never reading the cache"
check ./cmd/kith-relay "$models" "model work runs in the daemon"
check ./cmd/kith-relay "$drawing" "kith-relay is headless: the window draws"
check ./cmd/kith-proxy "$daemon_only" "it forwards to the bridge and keeps its answers, never reading its cache"
check ./cmd/kith-proxy "$models" "model work runs in the daemon"
check ./cmd/kith-proxy "$drawing" "kith-proxy is headless: it draws nothing"
check ./cmd/kith-gio "$daemon_only" "the window reaches everything through kithd" goolm,gio
check ./cmd/kith-gio "$models" "model work runs in the daemon" goolm,gio
check ./cmd/kith-gio "$drawing" "the window draws with Gio, not the terminal's libraries" goolm,gio
check ./cmd/kith-mailbox "^$mod/internal/(db|matrix|session|modelsetup|mesh|daemon)$" "a mailbox holds no replica and opens nothing it keeps"

(( status == 0 )) && echo "deps-check: OK"
exit $status
