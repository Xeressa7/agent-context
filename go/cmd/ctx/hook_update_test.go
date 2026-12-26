package main

import "testing"

// The update trigger must not depend on the hook itself working: a build with
// a broken hook could otherwise never be replaced.
func TestHookTriggersUpdateFirst(t *testing.T) {
	t.Chdir(t.TempDir())
	defer func(old func()) { maybeUpdate = old }(maybeUpdate)
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"index"}, 1},
		{[]string{"index", "--no-such-flag"}, 1},
		{[]string{"flush", "--tool", "claude", "--reason", "sessionend"}, 1},
		{[]string{"flush", "--no-such-flag"}, 1},
		{[]string{"--tool", "claude", "flush"}, 1},
		{[]string{"flush", "--reason", "precompact"}, 0},
		{[]string{"flush", "--sebep=precompact"}, 0},
		{[]string{"recall"}, 0},
		{[]string{"prompt"}, 0},
		{nil, 0},
	} {
		calls := 0
		maybeUpdate = func() { calls++ }
		env, _ := testEnv()
		runHook(env, tc.args)
		if calls != tc.want {
			t.Errorf("hook %v: %d calls, want %d", tc.args, calls, tc.want)
		}
	}

	maybeUpdate = func() { panic("first") }
	defer func() {
		if recover() != "first" {
			t.Error("the trigger must run before the hook")
		}
	}()
	env, _ := testEnv()
	runHook(env, []string{"flush"})
}
