//go:build e2e

package main

// The e2e build drives the demo through MyGo's automation socket:
//
//	go build -tags e2e -o /tmp/superman-ui-demo ./cmd/superman-ui-demo
//	MYGO_AUTOMATION=/tmp/superman.sock /tmp/superman-ui-demo
import _ "github.com/egoist/mygo/plugins/automation"
