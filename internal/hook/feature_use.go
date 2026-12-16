package hook

import (
	"context"
	"io"
)

// HandleFeatureUse reads one hook payload so the invocation can name the ethos
// skill or slash command it shows in use (diagnostic.SetHookInput). It writes
// nothing and never fails the hook: an unreadable payload is simply not counted.
func HandleFeatureUse(ctx context.Context, r io.Reader) {
	_, _ = readHookInput(ctx, r)
}
