//go:build e2e

package main

// The e2e build can be driven over MyGo's automation socket, for end-to-end
// checks of the desktop app:
//
//	go build -tags e2e -o /tmp/superman-e2e ./cmd/superman
//	MYGO_AUTOMATION=/tmp/superman-ui.sock /tmp/superman-e2e --fake
import _ "github.com/egoist/mygo/plugins/automation"
