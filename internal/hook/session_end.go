package hook

import (
	"fmt"

	"github.com/imtemp-dev/claude-bts/internal/metrics"
	"github.com/imtemp-dev/claude-bts/internal/state"
)

type sessionEndHandler struct{}

func NewSessionEndHandler() Handler {
	return &sessionEndHandler{}
}

func (h *sessionEndHandler) EventType() EventType {
	return EventSessionEnd
}

func (h *sessionEndHandler) Handle(input *HookInput) (*HookOutput, error) {
	root, err := input.ProjectRoot()
	if err != nil {
		return &HookOutput{}, nil
	}

	// Save recipe state
	recipe, err := state.ActiveRecipeFor(root, input.SessionID)
	if err != nil || recipe == nil || isObserver(recipe, input.SessionID) {
		return &HookOutput{}, nil
	}
	if err := state.SaveRecipeState(root, recipe); err != nil {
		fmt.Fprintf(errW(), "warning: save recipe state: %v\n", err)
	}

	// Build and save work state for cross-session resume
	ws, err := state.BuildWorkStateFor(root, input.SessionID)
	if err == nil && ws != nil {
		if err := state.SaveWorkState(root, ws); err != nil {
			fmt.Fprintf(errW(), "warning: save work state: %v\n", err)
		}
	}

	_ = metrics.Append(root, &metrics.MetricsEvent{
		Kind:      metrics.KindSessionEnd,
		SessionID: input.SessionID,
		RecipeID:  recipe.ID,
		Phase:     recipe.Phase,
	})

	return &HookOutput{}, nil
}
