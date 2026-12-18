package hook

import (
	"fmt"

	"github.com/imtemp-dev/claude-bts/internal/state"
)

// Registry maps event types to handlers.
type Registry struct {
	handlers map[EventType]Handler
}

// NewRegistry creates a registry with all handlers.
func NewRegistry(handlers ...Handler) *Registry {
	r := &Registry{
		handlers: make(map[EventType]Handler),
	}
	for _, h := range handlers {
		r.handlers[h.EventType()] = h
	}
	return r
}

// markSessionTurn keeps the session's turn marker (state.MarkSessionTurn):
// a prompt or a tool call means the session is in a turn, a stop that it
// is idle (a stop the hook blocks is followed by the next tool call), and
// the session's end marks it ended.  A review round the session took is
// answered only while it is in a turn (review.Attend, bts #208).  Written
// before the handler, which may return early, for every session.
func markSessionTurn(ev EventType, input *HookInput) {
	if input.SessionID == "" {
		return
	}
	root, err := input.ProjectRoot()
	if err != nil {
		return
	}
	switch ev {
	case EventUserPromptSubmit, EventPreToolUse, EventPostToolUse, EventPostToolUseFailure:
		state.MarkSessionTurn(root, input.SessionID, true)
	case EventStop:
		state.MarkSessionTurn(root, input.SessionID, false)
	case EventSessionEnd:
		state.ClearSessionTurn(root, input.SessionID)
	}
}

// Dispatch finds and executes the handler for the given event.
func (r *Registry) Dispatch(input *HookInput) (*HookOutput, error) {
	eventType := EventType(input.HookEventName)
	markSessionTurn(eventType, input)

	handler, ok := r.handlers[eventType]
	if !ok {
		// Unknown event — exit silently (don't break Claude Code)
		return &HookOutput{}, nil
	}

	output, err := handler.Handle(input)
	if err != nil {
		return nil, fmt.Errorf("handler %s: %w", eventType, err)
	}

	if output == nil {
		output = &HookOutput{}
	}

	return output, nil
}
