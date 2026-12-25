// Package steps is the registry of all setup steps in execution order.
// To add a step: implement engine.Step under internal/steps/<id> and append
// an instance in All.
package steps

import (
	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/aircon"
	"github.com/rmnicola/rn-setup/internal/steps/apps"
	"github.com/rmnicola/rn-setup/internal/steps/bitwarden"
	"github.com/rmnicola/rn-setup/internal/steps/calendar"
	"github.com/rmnicola/rn-setup/internal/steps/cleanup"
	"github.com/rmnicola/rn-setup/internal/steps/hardware"
	"github.com/rmnicola/rn-setup/internal/steps/keyboard"
	"github.com/rmnicola/rn-setup/internal/steps/links"
	"github.com/rmnicola/rn-setup/internal/steps/openrgb"
	"github.com/rmnicola/rn-setup/internal/steps/tpm"
)

// All returns every registered setup step in the canonical order:
// hardware/devices first, then cleanup, dotfiles links, apps (which rely on
// linked files such as the rn-pad user service), the calendar plugin under the linked bar clock, and finally the manual secret
// steps: bitwarden (which relies on rn-pad being installed) and aircon (which
// relies on helpers linked from Dotfiles).
func All() []engine.Step {
	return []engine.Step{
		tpm.New(),
		openrgb.New(),
		keyboard.New(),
		hardware.New(),
		cleanup.New(),
		links.New(),
		apps.New(),
		calendar.New(),
		bitwarden.New(),
		aircon.New(),
	}
}
