package screens

import "github.com/ai-poet/amadeus-system-new/internal/stage"

// SkinOption describes one selectable character skin in the stage skin picker.
type SkinOption struct {
	ID    stage.SkinID
	Label string
}

// SkinOptions lists all available skins in presentation order.
var SkinOptions = []SkinOption{
	{ID: stage.SkinDefault, Label: "默认皮肤"},
	{ID: stage.SkinChristmas, Label: "圣诞皮肤"},
}

// SkinPickerState is the pure state machine for the StageView 「换装」 selection modal.
type SkinPickerState struct {
	Open   bool
	Saving stage.SkinID
}

// OpenPanel opens the skin picker overlay.
func (s SkinPickerState) OpenPanel() SkinPickerState {
	s.Open = true
	return s
}

// ClosePanel closes the skin picker unless a skin switch is currently in flight.
// Returns the next state and whether the close request was handled (including blocked while saving).
func (s SkinPickerState) ClosePanel() (SkinPickerState, bool) {
	if !s.Open {
		return s, false
	}
	if s.Saving != "" {
		// Swallow Escape / Back / backdrop taps while saving so user cannot dismiss mid-flight.
		return s, true
	}
	s.Open = false
	return s, true
}

// BeginSelect processes tapping a skin option.
// Returns the next state and whether the caller should invoke SwitchSkin(target).
func (s SkinPickerState) BeginSelect(current, target stage.SkinID) (SkinPickerState, bool) {
	if s.Saving != "" {
		return s, false
	}
	if target != stage.SkinChristmas {
		target = stage.SkinDefault
	}
	if current == target {
		s.Open = false
		return s, false
	}
	s.Saving = target
	return s, true
}

// FinishSelect transitions out of the saving state once SwitchSkin finishes.
// On success the panel closes; on failure the panel remains open so the user sees the error toast and can retry.
func (s SkinPickerState) FinishSelect(err error) SkinPickerState {
	s.Saving = ""
	if err == nil {
		s.Open = false
	}
	return s
}
