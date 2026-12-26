package cli

import (
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/Xeressa7/agent-context/go/internal/store"
	"github.com/Xeressa7/agent-context/go/internal/update"
)

// SelfUpdateOptions carries the `ctx self-update` flags.
type SelfUpdateOptions struct {
	Check      bool
	Background bool
}

// SelfUpdate checks for or applies an update of the live install.
func SelfUpdate(env Env, opts SelfUpdateOptions) int {
	ctx := context.Background()
	if opts.Background {
		update.Maybe(ctx)
		return 0
	}
	if opts.Check {
		published, newer, err := update.Check(ctx)
		switch {
		case err != nil:
			env.printf("HATA: güncelleme denetlenemedi: %s\n", squeeze(err.Error()))
			return 2
		case newer:
			env.printf("güncelleme var: %s → %s\n", update.Current(), published)
		default:
			env.printf("✓ güncel: %s\n", update.Current())
		}
		return 0
	}
	if update.Disabled() {
		env.printf("güncelleme kapalı (CTX_NO_UPDATE)\n")
		return 0
	}
	build, updated, err := update.Run(ctx)
	switch {
	case err != nil:
		env.printf("HATA: güncellenemedi: %s\n", squeeze(err.Error()))
		return 2
	case updated:
		env.printf("✓ güncellendi: %s → %s\n", update.Current(), build)
	default:
		env.printf("✓ güncel: %s\n", build)
	}
	return 0
}

// Install makes the running binary the live install.
func Install(env Env) int {
	live, installed, err := update.Install()
	if err != nil {
		env.printf("HATA: kurulamadı: %s\n", squeeze(err.Error()))
		return 2
	}
	if !installed {
		env.printf("✓ zaten canlı kurulum: %s (%s)\n", store.TildePath(live), update.Current())
		return 0
	}
	env.printf("✓ kuruldu: %s (%s)\n", store.TildePath(live), update.Current())
	env.printf("  PATH'te değilse ekleyin: %s\n", filepath.Dir(live))
	return 0
}

// Version prints the running binary's identity.
func Version(env Env, asJSON bool) int {
	if !asJSON {
		env.printf("ctx %s\n", update.Current())
		return 0
	}
	raw, err := json.Marshal(update.Current())
	if err != nil {
		return 2
	}
	env.printf("%s\n", raw)
	return 0
}
