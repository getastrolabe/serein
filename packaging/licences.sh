#!/usr/bin/env bash
# Writes the licences of Serein and of everything its program is linked with.
set -euo pipefail
cd "$(dirname "$0")/.."
part() {
	printf '================ %s\n\n' "$1"
	shift
	cat "$@"
	printf '\n\n'
}
part Serein LICENSE
root=$(go env GOROOT)
[ -f "$root/LICENSE" ] || root=${root%/*} # where Homebrew puts it
part Go "$root/LICENSE"
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/serein | sort -u | while IFS='|' read -r name dir; do
	[ -n "$name" ] || continue
	part "$name" "$dir"/LICENSE*
	case $name in
	*/wails/v3*) # libraries it carries under their own licences
		part "$name, file dialogs" "$dir/internal/go-common-file-dialog/LICENSE"
		part "$name, WebView2 loader" "$dir/internal/webview2/webviewloader/LICENSE"
		;;
	esac
done
