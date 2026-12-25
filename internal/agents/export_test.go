package agents

import "time"

// SetKeepAlive changes how often held tool calls send a keep-alive, for
// tests.
func SetKeepAlive(d time.Duration) { keepAlive = d }

// SetToolTimeout changes a runtime's tool-call timeout, for tests.
func SetToolTimeout(name string, d time.Duration) {
	rt := runtimes[name]
	rt.toolTimeout = d
	runtimes[name] = rt
}
