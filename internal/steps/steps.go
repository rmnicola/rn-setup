// Package steps is the registry of all setup steps in execution order.
// To add a step: implement engine.Step under internal/steps/<id> and append
// an instance in All.
package steps

import (
	"github.com/rmnicola/rn-setup/internal/engine"
	"github.com/rmnicola/rn-setup/internal/steps/cleanup"
)

// All returns every registered setup step in the canonical order.
func All() []engine.Step {
	return []engine.Step{
		cleanup.New(),
	}
}
