package dnfbridge

import "testing"

func TestGameSessionEventQueueSizingDefaultsAndOverride(t *testing.T) {
	t.Run("unset defaults to 512/512", func(t *testing.T) {
		t.Setenv(gameSessionEventQueueSizeEnv, "")
		ev, cb := currentGameSessionEventQueueSizes()
		if ev != 512 || cb != 512 {
			t.Fatalf("got event=%d callback=%d, want 512/512", ev, cb)
		}
	})

	t.Run("explicit 256 yields 256/128", func(t *testing.T) {
		t.Setenv(gameSessionEventQueueSizeEnv, "256")
		ev, cb := currentGameSessionEventQueueSizes()
		if ev != 256 || cb != 128 {
			t.Fatalf("got event=%d callback=%d, want 256/128", ev, cb)
		}
	})
}
