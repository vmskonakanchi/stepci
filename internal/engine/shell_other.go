//go:build windows

package engine

import "context"

func watchTerminalResize(_ context.Context, _ int, _ func(w, h uint)) func() {
	return func() {}
}
